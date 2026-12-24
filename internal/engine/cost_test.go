package engine_test

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"newton/internal/runner"
	"newton/internal/store"
)

// costOf est un résultat réussi de la session « s » dont le CLI rend le coût total.
func costOf(total float64) runner.Result {
	r := out("")
	r.CostUSD = total
	return r
}

// asks est un résultat qui pose une question, avec le coût total rendu par le CLI.
func asks(total float64) runner.Result {
	r := costOf(total)
	r.Structured = json.RawMessage(`{"status":"question","question":"?"}`)
	return r
}

// cutAt est une coupure de quota de la session « s » avec le coût total rendu par le CLI.
func (b *bench) cutAt(total float64) runner.Result {
	r := quotaCut("s", b.clock().Add(time.Hour).Unix())
	r.CostUSD = total
	return r
}

func (b *bench) reply(t *testing.T, ticket int64) {
	t.Helper()
	if err := b.e.Answer(ticket, "oui"); err != nil {
		t.Fatal(err)
	}
	b.drain()
}

// wantCosts vérifie les coûts enregistrés des exécutions d'un agent, dans l'ordre.
func (b *bench) wantCosts(t *testing.T, ticket int64, agent string, want ...float64) []store.Run {
	t.Helper()
	all, err := b.s.RunsByTicket(ticket)
	if err != nil {
		t.Fatal(err)
	}
	var runs []store.Run
	var got []float64
	for _, r := range all {
		if r.Agent == agent {
			runs = append(runs, r)
			got = append(got, r.CostUSD)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("coûts %v, attendus %v", got, want)
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-9 {
			t.Fatalf("coûts %v, attendus %v", got, want)
		}
	}
	return runs
}

// asked lance un ticket dont l'analyste rend les résultats donnés, et répond à chacune des n questions.
func asked(t *testing.T, n int, results ...runner.Result) (*bench, store.Ticket) {
	t.Helper()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", results...)
	tk := b.ticket(t, "feature", "A")
	b.drain()
	for range n {
		b.reply(t, tk.ID)
	}
	calls := b.f.callsOf("analyste")
	for i, c := range calls[1:] {
		if c.Resume == "" {
			t.Fatalf("appel %d : la session n'est pas reprise", i+1)
		}
	}
	return b, tk
}

// Critère 1 : session neuve, le coût du CLI tel quel.
func TestCostOfFreshSession(t *testing.T) {
	t.Parallel()
	b, tk := asked(t, 0, costOf(0.6123))
	if r := b.wantCosts(t, tk.ID, "analyste", 0.6123); r[0].CostUSD != 0.6123 {
		t.Fatal(r[0].CostUSD)
	}
}

// Critères 2 et 11 : une reprise après une question ; le reste est enregistré comme rendu.
func TestCostOfResume(t *testing.T) {
	t.Parallel()
	last := costOf(0.7)
	last.DurationMS, last.Usage = 4321, runner.Usage{Input: 1, Output: 2, CacheRead: 3, CacheCreation: 4}
	b, tk := asked(t, 1, asks(0.6), last)
	r := b.wantCosts(t, tk.ID, "analyste", 0.6, 0.1)[1]
	if r.DurationMS != 4321 || r.InputTokens != 1 || r.OutputTokens != 2 || r.CacheReadTokens != 3 ||
		r.CacheCreationTokens != 4 || r.Status != "done" || r.SessionID != "s" {
		t.Fatalf("%+v", r)
	}
}

// Critère 3 : deux reprises de suite ; la somme est le dernier cumul.
func TestCostOfTwoResumes(t *testing.T) {
	t.Parallel()
	b, tk := asked(t, 2, asks(0.6), asks(0.7), costOf(1.0))
	sum := 0.0
	for _, r := range b.wantCosts(t, tk.ID, "analyste", 0.6, 0.1, 0.3) {
		sum += r.CostUSD
	}
	if math.Abs(sum-1.0) > 1e-9 {
		t.Fatal(sum)
	}
}

// Critère 4 : reprise après une coupure de quota sur le même abonnement.
func TestCostOfResumeAfterQuota(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", b.cutAt(0.6), costOf(0.7))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	b.advance(2 * time.Hour)
	b.drain()
	if c := b.f.callsOf("analyste"); len(c) != 2 || c[1].Resume != "s" {
		t.Fatalf("%+v", c)
	}
	b.wantCosts(t, tk.ID, "analyste", 0.6, 0.1)
}

// Critère 5 : bascule d'abonnement, que le CLI rende un cumul ou reparte de zéro.
func TestCostOfSwitchedResume(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ total, want float64 }{
		"cumul":           {0.7, 0.1},
		"reparti de zéro": {0.05, 0.05},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.happy()
			b.twoSubs(t)
			b.weights(t, 1, map[int64]int{1: 5, 2: 0})
			b.f.set("analyste", b.cutAt(0.6), costOf(c.total))
			tk := b.ticket(t, "feature", "A")
			b.drain()
			path := b.transcriptOf(t, 1, "s")
			b.weights(t, 1, map[int64]int{1: 5, 2: 3})
			b.drain()
			if calls := b.f.callsOf("analyste"); len(calls) != 2 || calls[1].Resume != path {
				t.Fatalf("%+v", calls)
			}
			b.wantCosts(t, tk.ID, "analyste", 0.6, c.want)
		})
	}
}

// Critère 6 : une reprise coupée qui rend 0 $, ou le cumul précédent, ne fausse pas la suivante.
func TestCostAfterRunWithoutCost(t *testing.T) {
	t.Parallel()
	for name, cut := range map[string]float64{"zéro": 0, "cumul précédent": 0.6} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.happy()
			b.f.set("analyste", asks(0.6), b.cutAt(cut), costOf(0.9))
			tk := b.ticket(t, "feature", "A")
			b.drain()
			b.reply(t, tk.ID)
			b.advance(2 * time.Hour)
			b.drain()
			if c := b.f.callsOf("analyste"); len(c) != 3 || c[2].Resume != "s" {
				t.Fatalf("%+v", c)
			}
			b.wantCosts(t, tk.ID, "analyste", 0.6, 0, 0.3)
		})
	}
}

// Critère 7 : une session neuve garde le coût entier, même sous le même identifiant de session.
func TestCostOfNewSessionAfterAnother(t *testing.T) {
	t.Parallel()
	t.Run("retour du Relecteur", func(t *testing.T) {
		b := newBench(t)
		b.happy()
		b.s.SetProjectAutonomous(1, true)
		b.f.set("developpeur", costOf(0.6), costOf(0.7))
		b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
		tk := b.ticket(t, "feature", "A")
		b.drain()
		b.wantCosts(t, tk.ID, "developpeur", 0.6, 0.7)
	})
	t.Run("relance après échec", func(t *testing.T) {
		failed := costOf(0.6)
		failed.IsError, failed.Text = true, "erreur passagère"
		b := newBench(t)
		b.happy()
		b.f.set("analyste", failed, costOf(0.7))
		tk := b.ticket(t, "feature", "A")
		b.drain()
		b.wantCosts(t, tk.ID, "analyste", 0.6, 0.7)
	})
	t.Run("reprise refusée", func(t *testing.T) {
		b := newBench(t)
		b.happy()
		b.twoSubs(t)
		b.weights(t, 1, map[int64]int{1: 5, 2: 0})
		b.f.set("analyste", b.cutAt(0.6), runner.Result{IsError: true, Text: "No conversation found"}, costOf(0.7))
		tk := b.ticket(t, "feature", "A")
		b.drain()
		b.transcriptOf(t, 1, "s")
		b.weights(t, 1, map[int64]int{1: 5, 2: 3})
		b.drain()
		if c := b.f.callsOf("analyste"); len(c) != 3 || c[2].Resume != "" {
			t.Fatalf("%+v", c)
		}
		b.wantCosts(t, tk.ID, "analyste", 0.6, 0, 0.7)
	})
}

// Critère 8 : un coût rendu inférieur au cumul est gardé tel quel, puis sert de cumul.
func TestCostNeverNegative(t *testing.T) {
	t.Parallel()
	b, tk := asked(t, 2, asks(0.6), asks(0.2), costOf(0.5))
	b.wantCosts(t, tk.ID, "analyste", 0.6, 0.2, 0.3)
}

// Critère 9 : une session notée en cumul avant la correction, puis reprise.
func TestCostAcrossUpdate(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", asks(0.6), costOf(1.0))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	// L'ancien Newton reprend la session : il note le cumul comme coût, sans rien garder d'autre.
	old, err := b.s.StartRun(tk.ID, 1, "analyste", "opus")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.s.FinishRun(old.ID, "question", store.RunOutcome{SessionID: "s", CostUSD: 0.7}); err != nil {
		t.Fatal(err)
	}
	q, err := b.s.AskQuestion(tk.ID, old.ID, "encore ?")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.s.AnswerQuestion(q.ID, "oui"); err != nil {
		t.Fatal(err)
	}
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "idle" })
	b.drain()
	b.wantCosts(t, tk.ID, "analyste", 0.6, 0.7, 0.3)
}
