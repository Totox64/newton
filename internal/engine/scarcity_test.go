package engine_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"newton/internal/runner"
	"newton/internal/store"
)

// scarceBench prépare le projet « boutique » (A, id 1) et un second projet « second » (B, id 2) sur l'abonnement S1 (id 1),
// à 85 % sur la fenêtre de 5 heures. A pèse 5 sur S1 et B 2.
func scarceBench(t *testing.T) *bench {
	t.Helper()
	b := newBench(t)
	b.happy()
	b.project(t, "second")
	b.weights(t, 1, map[int64]int{1: 5})
	b.weights(t, 2, map[int64]int{1: 2})
	b.heat(t, 1, 0.85)
	return b
}

func (b *bench) heat(t *testing.T, sub int64, five float64) {
	t.Helper()
	if err := b.s.UpdateQuota(sub, store.QuotaUpdate{Status: "allowed", FiveHourUtil: five}); err != nil {
		t.Fatal(err)
	}
}

func (b *bench) ticketOf(t *testing.T, project int64, title string) store.Ticket {
	t.Helper()
	tk, err := b.s.CreateTicket(project, "feature", title, "description de "+title)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// callsFor rend les appels faits pour un projet, tickets ou Éclaireur.
func (b *bench) callsFor(project string) []runner.Spec {
	var out []runner.Spec
	for _, c := range b.f.all() {
		if strings.Contains(c.WorkDir, "/"+project+"/") || strings.Contains(c.Prompt, "Projet : "+project+" ") {
			out = append(out, c)
		}
	}
	return out
}

// tickHeld fait un passage en gardant les agents lancés en cours, puis les laisse finir un seul tour.
func (b *bench) tickHeld() int {
	release := b.f.hold()
	n := b.e.Tick(context.Background())
	release()
	b.e.Wait()
	return n
}

func TestScarceBlocksWeakerProject(t *testing.T) {
	t.Parallel()
	b := scarceBench(t)
	b.ticketOf(t, 1, "A")
	tb := b.ticketOf(t, 2, "B")
	if n := b.tickHeld(); n != 1 {
		t.Fatalf("%d lancements au lieu de 1 (A seul)", n)
	}
	if len(b.callsFor("second")) != 0 {
		t.Fatalf("B a démarré : %+v", b.callsFor("second"))
	}
	if got, _ := b.s.Ticket(tb.ID); got.State != "idle" {
		t.Fatalf("%+v", got)
	}
}

func TestScarceBlockedTicketTakesNoSlotAndLeavesBySelf(t *testing.T) {
	t.Parallel()
	b := scarceBench(t)
	b.ticketOf(t, 1, "A1")
	b.ticketOf(t, 1, "A2")
	tb := b.ticketOf(t, 2, "B")
	if n := b.tickHeld(); n != 2 {
		t.Fatalf("%d lancements au lieu de 2", n)
	}
	if len(b.callsFor("second")) != 0 {
		t.Fatal("B a démarré")
	}
	if got, _ := b.s.Ticket(tb.ID); got.State != "idle" {
		t.Fatalf("%+v", got)
	}
	// A finit tout son travail : le blocage cesse et B repart seul.
	b.drain()
	if len(b.callsFor("second")) == 0 {
		t.Fatal("B n'est pas reparti seul")
	}
}

func TestScarceFallsBackToOtherSubscription(t *testing.T) {
	t.Parallel()
	b := scarceBench(t)
	b.twoSubs(t)
	b.weights(t, 1, map[int64]int{1: 5, 2: 0})
	b.weights(t, 2, map[int64]int{1: 2, 2: 1})
	b.ticketOf(t, 1, "A")
	b.ticketOf(t, 2, "B")
	b.tickHeld()
	c := b.callsFor("second")
	if len(c) == 0 || c[0].Token != "tokB" {
		t.Fatalf("%+v", c)
	}
}

// Chaque fin de blocage laisse B démarrer sur S1 au passage suivant.
func TestScarceEnds(t *testing.T) {
	t.Parallel()
	ends := map[string]func(t *testing.T, b *bench, a store.Ticket){
		"pause": func(t *testing.T, b *bench, a store.Ticket) {
			b.s.UpdateTicket(a.ID, func(x *store.Ticket) { x.Paused = true })
		},
		"archive": func(t *testing.T, b *bench, a store.Ticket) {
			b.s.UpdateTicket(a.ID, func(x *store.Ticket) { x.Archived = true })
		},
		"question": func(t *testing.T, b *bench, a store.Ticket) {
			b.s.UpdateTicket(a.ID, func(x *store.Ticket) { x.State = "question" })
		},
		"poids": func(t *testing.T, b *bench, a store.Ticket) { b.weights(t, 1, map[int64]int{1: 0}) },
		"quota": func(t *testing.T, b *bench, a store.Ticket) { b.heat(t, 1, 0.5) },
		"fenetre": func(t *testing.T, b *bench, a store.Ticket) {
			b.s.UpdateQuota(1, store.QuotaUpdate{FiveHourUtil: 0.9, FiveHourResetsAt: b.clock().Add(-time.Minute).Unix()})
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			b := scarceBench(t)
			a := b.ticketOf(t, 1, "A")
			b.ticketOf(t, 2, "B")
			end(t, b, a)
			b.tickHeld()
			if c := b.callsFor("second"); len(c) == 0 || c[0].Token != "tok" {
				t.Fatalf("B n'a pas démarré : %+v", b.f.all())
			}
		})
	}
}

// Option 2 : A (5 sur S1 et S2) part sur S2, le moins consommé ; B, sans S2, démarre sur S1.
func TestScarceStrongerProjectLeavingElsewhereDoesNotBlock(t *testing.T) {
	t.Parallel()
	b := scarceBench(t)
	b.twoSubs(t)
	b.heat(t, 2, 0.10)
	b.weights(t, 1, map[int64]int{1: 5, 2: 5})
	b.weights(t, 2, map[int64]int{1: 2, 2: 0})
	b.ticketOf(t, 1, "A")
	b.ticketOf(t, 2, "B")
	b.tickHeld()
	a, bb := b.callsFor("boutique"), b.callsFor("second")
	if len(a) == 0 || a[0].Token != "tokB" || len(bb) == 0 || bb[0].Token != "tok" {
		t.Fatalf("A %+v B %+v", a, bb)
	}
}

func TestScarceUnderThresholdNothingChanges(t *testing.T) {
	t.Parallel()
	b := scarceBench(t)
	b.heat(t, 1, 0.79)
	b.ticketOf(t, 1, "A")
	b.ticketOf(t, 2, "B")
	if n := b.tickHeld(); n != 2 {
		t.Fatal(n)
	}
}

func TestScarceNoStrongerWorkMeansNoBlock(t *testing.T) {
	t.Parallel()
	b := scarceBench(t)
	b.ticketOf(t, 2, "B")
	b.heat(t, 1, 0.99)
	if n := b.tickHeld(); n != 1 {
		t.Fatal(n)
	}
}

func TestScarceEqualWeightsDoNotBlock(t *testing.T) {
	t.Parallel()
	b := scarceBench(t)
	b.weights(t, 2, map[int64]int{1: 5})
	b.ticketOf(t, 1, "A")
	b.ticketOf(t, 2, "B")
	if n := b.tickHeld(); n != 2 {
		t.Fatal(n)
	}
}

func TestScarceScouts(t *testing.T) {
	t.Parallel()
	scout := runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"done","section":"x"}`)}
	// L'Éclaireur de B est retenu par un ticket de A.
	b := scarceBench(t)
	b.f.set("eclaireur", scout)
	b.s.ResetLaunch(2)
	b.ticketOf(t, 1, "A")
	b.tickHeld()
	if len(b.f.callsOf("eclaireur")) != 0 {
		t.Fatal("Éclaireur de B parti")
	}
	// Un Éclaireur à lancer pour A retient le ticket de B.
	b = scarceBench(t)
	b.f.set("eclaireur", scout)
	b.s.ResetLaunch(1)
	b.ticketOf(t, 2, "B")
	b.tickHeld()
	if len(b.callsFor("second")) != 0 || len(b.f.callsOf("eclaireur")) != 1 {
		t.Fatalf("%+v", b.f.all())
	}
}

// Une session coupée par le quota suit la règle d'un lancement (critères 1 et 3) : en rareté de A, réservé à un projet
// plus fort, elle part sur B si le projet y est autorisé, sinon elle attend.
func TestScarceCutSessionFollowsLaunchRule(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		bW    int
		calls int
	}{{"B autorisé : bascule", 1, 2}, {"B à 0 : attente", 0, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBench(t)
			b.happy()
			b.project(t, "second")
			b.twoSubs(t)
			b.weights(t, 1, map[int64]int{1: 0, 2: 0}) // A n'a rien à lancer pour l'instant
			b.weights(t, 2, map[int64]int{1: 2, 2: 0})
			reset := b.clock().Add(time.Hour).Unix()
			b.f.set("analyste", quotaCut("sq", reset), out(""))
			b.ticketOf(t, 2, "B")
			b.drain()
			if runs, _ := b.s.RunsByTicket(1); len(runs) != 1 || runs[0].SubscriptionID != 1 || runs[0].Status != "quota" {
				t.Fatalf("%+v", runs)
			}
			b.advance(2 * time.Hour)
			b.weights(t, 1, map[int64]int{1: 5, 2: 0})
			b.weights(t, 2, map[int64]int{1: 2, 2: tc.bW})
			b.heat(t, 1, 0.85)
			b.ticketOf(t, 1, "A")
			b.tickHeld()
			c := b.callsFor("second")
			if len(c) != tc.calls || (tc.calls == 2 && c[1].Token != "tokB") {
				t.Fatalf("%+v", c)
			}
		})
	}
}

// Une exécution déjà démarrée n'est jamais interrompue.
func TestScarceDoesNotInterruptRunning(t *testing.T) {
	t.Parallel()
	b := scarceBench(t)
	b.heat(t, 1, 0.1)
	tb := b.ticketOf(t, 2, "B")
	release := b.f.hold()
	b.e.Tick(context.Background())
	b.heat(t, 1, 0.9)
	b.ticketOf(t, 1, "A")
	b.e.Tick(context.Background())
	release()
	b.e.Wait()
	runs, _ := b.s.RunsByTicket(tb.ID)
	if len(runs) == 0 || runs[0].Status == "interrupted" {
		t.Fatalf("%+v", runs)
	}
}

// La fin d'une fenêtre remet son taux à 0 en base : les écrans le voient.
func TestScarceElapsedWindowIsClearedInStore(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.s.UpdateQuota(1, store.QuotaUpdate{FiveHourUtil: 0.9, FiveHourResetsAt: b.clock().Add(-time.Minute).Unix(), SevenDayUtil: 0.3})
	before, _ := b.s.Changes()
	b.e.Tick(context.Background())
	sub, _ := b.s.Subscription(1)
	if sub.FiveHourUtil != 0 || sub.SevenDayUtil != 0.3 {
		t.Fatalf("%+v", sub)
	}
	if after, _ := b.s.Changes(); after <= before {
		t.Fatal("aucun changement vu")
	}
}
