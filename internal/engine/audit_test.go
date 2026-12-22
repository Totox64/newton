package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/gitops"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/workflow"
)

// auditBench : le projet du banc est celui de Newton, sans audit automatique.
func auditBench(t *testing.T) *bench {
	t.Helper()
	b := newBench(t)
	if err := b.s.SetNewton(1, true); err != nil {
		t.Fatal(err)
	}
	d := b.deps()
	d.NoAutoAudit = true
	b.e = engine.New(d)
	return b
}

func prop(kind, title string) string {
	raw, _ := json.Marshal(map[string]string{"type": kind, "title": title, "description": "## Constaté\n\n3 fois"})
	return string(raw)
}

// audited fabrique le résultat d'une passe.
func audited(props ...string) runner.Result {
	r := out("")
	r.Structured = json.RawMessage(`{"status":"done","proposals":[` + strings.Join(props, ",") + `]}`)
	return r
}

func (b *bench) start(t *testing.T) {
	t.Helper()
	if err := b.e.StartAudit(1); err != nil {
		t.Fatal(err)
	}
}

func (b *bench) lastAudit(t *testing.T) store.Audit {
	t.Helper()
	a, ok, err := b.s.LastAudit(1)
	if err != nil || !ok {
		t.Fatal("aucun audit", err)
	}
	return a
}

func (b *bench) proposals(t *testing.T) []store.Ticket {
	t.Helper()
	all, err := b.s.TicketsByProject(1)
	if err != nil {
		t.Fatal(err)
	}
	var found []store.Ticket
	for _, tk := range all {
		if tk.Step == store.StepPropositions {
			found = append(found, tk)
		}
	}
	return found
}

func titles(tickets []store.Ticket) string {
	var out []string
	for _, tk := range tickets {
		out = append(out, tk.Title)
	}
	return strings.Join(out, ",")
}

// refs rend les branches et le dernier commit du clone, et ses dossiers de travail.
func (b *bench) refs(t *testing.T) string {
	t.Helper()
	var all string
	for _, args := range [][]string{{"for-each-ref"}, {"worktree", "list"}} {
		c := exec.Command("git", args...)
		c.Dir = filepath.Join(b.data, "repos", "boutique")
		o, err := c.CombinedOutput()
		if err != nil {
			t.Fatal(string(o))
		}
		all += string(o)
	}
	return all
}

func TestAuditPassPromptAndProposals(t *testing.T) {
	b := auditBench(t)
	rejected := b.proposal(t, "Sujet refusé")
	b.s.RejectProposal(rejected.ID, "déjà traité ailleurs")
	b.proposal(t, "Proposition en attente")
	open := b.ticket(t, "bug", "Ticket ouvert")
	b.s.UpdateTicket(open.ID, func(x *store.Ticket) { x.Paused = true })
	done := b.ticket(t, "bug", "Ticket fini")
	b.s.UpdateTicket(done.ID, func(x *store.Ticket) { x.Step = "termine" })
	b.happy()
	var dirs []string
	b.f.do("auditeur", func(dir string) { dirs = append(dirs, dir) })
	b.f.set("auditeur", audited(prop("bug", "Première"), prop("feature", "  SUJET REFUSÉ "), prop("feature", "Deuxième")),
		audited(), audited())
	before := b.refs(t)
	b.start(t)
	b.e.Tick(context.Background())
	b.e.Wait()

	c := b.f.callsOf("auditeur")
	if len(c) != 1 || c[0].Model != "opus" || !strings.Contains(c[0].Schema, "proposals") {
		t.Fatalf("%d appels %+v", len(c), c)
	}
	for _, want := range []string{"Passe : fiabilité", "Propositions encore permises : 5", "Sujet refusé", "déjà traité ailleurs",
		"Proposition en attente", "Ticket ouvert"} {
		if !strings.Contains(c[0].Prompt, want) {
			t.Errorf("%q absent de la consigne :\n%s", want, c[0].Prompt)
		}
	}
	if strings.Contains(c[0].Prompt, "Ticket fini") {
		t.Error("un ticket terminé n'est pas ouvert")
	}
	if got := titles(b.proposals(t)); got != "Proposition en attente,Première,Deuxième" {
		t.Fatal(got)
	}
	first := b.proposals(t)[1]
	if first.Kind != "bug" || first.Origin != (store.Origin{Audit: "1", Pass: "fiabilité"}) || first.Description == "" {
		t.Fatalf("%+v", first)
	}
	a := b.lastAudit(t)
	if a.Created != 2 || a.Discarded != 1 || a.Pass != store.PassUsage {
		t.Fatalf("%+v", a)
	}
	m, err := b.s.AuditRuns(1)
	if err != nil || len(m) != 1 {
		t.Fatal(m, err)
	}
	for id, ar := range m {
		run, err := b.s.Run(id)
		if err != nil || run.Agent != "auditeur" || run.TicketID != 0 || run.ProjectID != 1 || run.Status != "done" {
			t.Fatalf("%+v %v", run, err)
		}
		if ar != (store.AuditRun{Audit: a.ID, Pass: store.PassFiabilite}) {
			t.Fatal(ar)
		}
	}
	if len(dirs) != 1 || filepath.Base(dirs[0]) != "auditeur" {
		t.Fatal(dirs)
	}
	if after := b.refs(t); after != before {
		t.Fatalf("dépôt modifié :\n%s\n---\n%s", before, after)
	}

	// La passe suivante voit les propositions de la précédente.
	b.e.Tick(context.Background())
	b.e.Wait()
	p := b.f.callsOf("auditeur")[1].Prompt
	if !strings.Contains(p, "Première") || !strings.Contains(p, "Passe : usage") || !strings.Contains(p, "permises : 3") {
		t.Fatal(p)
	}
}

func TestAuditKeepsFirstUpToCap(t *testing.T) {
	if engine.MaxAuditProposals != 5 {
		t.Fatal(engine.MaxAuditProposals)
	}
	b := auditBench(t)
	b.f.set("auditeur", audited(prop("bug", "p1"), prop("bug", "p2"), prop("bug", "p3")),
		audited(prop("bug", "p4"), prop("bug", "p5"), prop("bug", "p6"), prop("bug", "p7")), audited(prop("bug", "p8")))
	b.start(t)
	b.drain()
	if got := titles(b.proposals(t)); got != "p1,p2,p3,p4,p5" {
		t.Fatal(got)
	}
	a := b.lastAudit(t)
	if a.State != store.AuditDone || a.Pass != store.PassUsage || a.Created != 5 || a.Discarded != 2 || len(b.f.callsOf("auditeur")) != 2 {
		t.Fatalf("%+v %d", a, len(b.f.callsOf("auditeur")))
	}
}

func passes(calls []runner.Spec) string {
	var out []string
	for _, c := range calls {
		for _, kv := range c.Env {
			if v, ok := strings.CutPrefix(kv, "NEWTON_PASSE="); ok {
				out = append(out, v)
			}
		}
	}
	return strings.Join(out, ",")
}

func (b *bench) step(ctx context.Context) int {
	n := b.e.Tick(ctx)
	b.e.Wait()
	return n
}

func TestAuditRunsFourPassesInOrder(t *testing.T) {
	b := auditBench(t)
	b.f.set("auditeur", audited())
	before := b.refs(t)
	b.start(t)
	release := b.f.hold()
	b.e.Tick(context.Background())
	if n := b.e.Tick(context.Background()); n != 0 {
		t.Fatal("deux passes en parallèle")
	}
	release()
	b.e.Wait()
	b.drain()
	c := b.f.callsOf("auditeur")
	if got := passes(c); got != "fiabilite,usage,tokens,ergonomie" || b.f.peak != 1 {
		t.Fatal(got, b.f.peak)
	}
	a := b.lastAudit(t)
	if a.State != store.AuditDone || a.Created != 0 || a.Discarded != 0 || len(b.proposals(t)) != 0 || b.refs(t) != before {
		t.Fatalf("%+v", a)
	}
}

func TestAuditFailureRetriesOnceThenStops(t *testing.T) {
	bad := map[string]runner.Result{
		"erreur du CLI": {IsError: true, Text: "CHAINE-TEMOIN"},
		"question":      {Structured: json.RawMessage(`{"status":"question","question":"?","proposals":[]}`)},
		"sans liste":    {Structured: json.RawMessage(`{"status":"done"}`)},
		"type inconnu":  audited(prop("idee", "t")),
		"titre vide":    audited(prop("bug", " ")),
	}
	for name, res := range bad {
		t.Run(name, func(t *testing.T) {
			b := auditBench(t)
			b.f.set("auditeur", audited(prop("bug", "gardée")), res)
			before := b.refs(t)
			b.start(t)
			b.drain()
			a := b.lastAudit(t)
			if a.State != store.AuditFailed || a.Pass != store.PassUsage || a.Error == "" || a.Created != 1 {
				t.Fatalf("%+v", a)
			}
			if got := passes(b.f.callsOf("auditeur")); got != "fiabilite,usage,usage" {
				t.Fatal(got)
			}
			if titles(b.proposals(t)) != "gardée" || b.refs(t) != before {
				t.Fatal(titles(b.proposals(t)))
			}
			fails, retries := eventsOf(t, b.s, store.EventEchec), eventsOf(t, b.s, store.EventRelance)
			if len(fails) != 2 || len(retries) != 1 || fails[1].RunID == 0 || retries[0].ProjectID != 1 {
				t.Fatalf("%+v %+v", fails, retries)
			}
			for _, e := range append(fails, retries...) {
				if strings.Contains(e.Message, "CHAINE-TEMOIN") {
					t.Fatal(e.Message)
				}
			}
			// Arrêté : il ne repart pas tout seul.
			b.drain()
			if n := len(b.f.callsOf("auditeur")); n != 3 {
				t.Fatal(n)
			}
		})
	}
}

// Un échec avant l'enregistrement de l'exécution (dépôt illisible) laisse aussi ses événements.
func TestAuditFailureBeforeRun(t *testing.T) {
	b := auditBench(t)
	if err := os.RemoveAll(filepath.Join(b.data, "repos", "boutique")); err != nil {
		t.Fatal(err)
	}
	b.start(t)
	b.drain()
	a := b.lastAudit(t)
	if a.State != store.AuditFailed || len(eventsOf(t, b.s, store.EventEchec)) != 2 || len(eventsOf(t, b.s, store.EventRelance)) != 1 || len(b.f.all()) != 0 {
		t.Fatalf("%+v %+v", a, eventsOf(t, b.s, store.EventEchec))
	}
}

func TestAuditQuotaIsNotAFailure(t *testing.T) {
	b := auditBench(t)
	cut := runner.Result{SessionID: "s", IsError: true, Text: "You've hit your session limit",
		Quota: &runner.Quota{Status: "rejected", ResetsAt: b.clock().Unix() + 600}}
	b.f.set("auditeur", cut, audited())
	b.start(t)
	b.drain()
	a := b.lastAudit(t)
	sub, _ := b.s.Subscription(1)
	if a.State != store.AuditIdle || a.Tries != 0 || a.Pass != store.PassFiabilite || sub.ExhaustedUntil == 0 || len(b.f.all()) != 1 {
		t.Fatalf("%+v %+v", a, sub)
	}
	b.advance(11 * time.Minute)
	b.drain()
	if got := passes(b.f.callsOf("auditeur")); got != "fiabilite,fiabilite,usage,tokens,ergonomie" || b.lastAudit(t).State != store.AuditDone {
		t.Fatal(got)
	}
}

func TestAuditSurvivesRestart(t *testing.T) {
	b := auditBench(t)
	b.f.set("auditeur", audited())
	b.f.hold()
	b.start(t)
	ctx, cancel := context.WithCancel(context.Background())
	b.e.Tick(ctx)
	for deadline := time.Now().Add(5 * time.Second); len(b.f.all()) == 0; sleepShort() {
		if time.Now().After(deadline) {
			t.Fatal("passe non lancée")
		}
	}
	cancel()
	b.e.Wait()
	a := b.lastAudit(t)
	if a.State != store.AuditIdle || a.Tries != 0 || len(eventsOf(t, b.s, store.EventEchec)) != 0 {
		t.Fatalf("%+v", a)
	}
	b.f.block = nil
	d := b.deps()
	d.NoAutoAudit = true
	b.e = engine.New(d)
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if got := passes(b.f.callsOf("auditeur")); got != "fiabilite,fiabilite,usage,tokens,ergonomie" {
		t.Fatal(got)
	}
}

func TestAuditWaitsForSubscription(t *testing.T) {
	b := auditBench(t)
	b.f.set("auditeur", audited())
	if err := b.s.SetWeights(1, map[int64]int{1: 0}); err != nil {
		t.Fatal(err)
	}
	b.start(t)
	b.drain()
	if a := b.lastAudit(t); a.State != store.AuditIdle || a.Tries != 0 || len(b.f.all()) != 0 {
		t.Fatalf("%+v", a)
	}
	b.s.SetWeights(1, map[int64]int{1: 3})
	b.drain()
	if a := b.lastAudit(t); a.State != store.AuditDone {
		t.Fatalf("%+v", a)
	}
}

func TestAuditCountsAsAnAgent(t *testing.T) {
	b := auditBench(t)
	b.happy()
	b.f.set("auditeur", audited())
	// Deux projets : un seul n'a que 3 tickets en cours.
	if _, err := gitops.Clone(context.Background(), remote(t), filepath.Join(b.data, "repos", "second")); err != nil {
		t.Fatal(err)
	}
	second, _ := b.s.CreateProject("second", "inutile", "main")
	b.s.SetLaunch(second.ID, "done", "", "")
	for i := range 4 {
		b.ticket(t, "feature", fmt.Sprint("t", i))
		b.s.CreateTicket(second.ID, "feature", fmt.Sprint("s", i), "d")
	}
	b.start(t)
	release := b.f.hold()
	b.e.Tick(context.Background())
	for deadline := time.Now().Add(5 * time.Second); len(b.f.all()) < workflow.MaxAgents; sleepShort() {
		if time.Now().After(deadline) {
			t.Fatal(len(b.f.all()))
		}
	}
	if st := b.e.SchedForTest(); st.Agents != workflow.MaxAgents {
		t.Fatal(st.Agents)
	}
	b.e.Tick(context.Background())
	if n := len(b.f.all()); n != workflow.MaxAgents || len(b.f.callsOf("auditeur")) != 1 {
		t.Fatal(n)
	}
	release()
	b.e.Wait()
}

// autoBench : le projet du banc est celui de Newton, audit automatique actif.
func autoBench(t *testing.T) *bench {
	t.Helper()
	b := newBench(t)
	if err := b.s.SetNewton(1, true); err != nil {
		t.Fatal(err)
	}
	b.f.set("auditeur", audited())
	return b
}

func (b *bench) auditCount(t *testing.T) int {
	t.Helper()
	return len(b.f.callsOf("auditeur")) / len(store.AuditPasses)
}

func TestAuditAutomaticWeekly(t *testing.T) {
	if engine.AuditInterval != 7*24*time.Hour {
		t.Fatal(engine.AuditInterval)
	}
	b := autoBench(t)
	b.drain() // premier audit : dès que le tableau est vide
	if b.auditCount(t) != 1 || !b.lastAudit(t).Auto {
		t.Fatal(b.auditCount(t))
	}
	b.advance(engine.AuditInterval - time.Second)
	b.drain()
	if b.auditCount(t) != 1 {
		t.Fatal("parti avant 7 jours")
	}
	b.advance(time.Second)
	b.drain()
	if b.auditCount(t) != 2 {
		t.Fatal("pas parti à 7 jours")
	}
	// Un audit à la demande repousse l'automatique.
	b.advance(3 * 24 * time.Hour)
	b.start(t)
	b.drain()
	if b.auditCount(t) != 3 || b.lastAudit(t).Auto {
		t.Fatal(b.auditCount(t))
	}
	b.advance(engine.AuditInterval - time.Second)
	b.drain()
	if b.auditCount(t) != 3 {
		t.Fatal("parti moins de 7 jours après l'audit à la demande")
	}
	b.advance(time.Second)
	b.drain()
	if b.auditCount(t) != 4 {
		t.Fatal(b.auditCount(t))
	}
}

func TestAuditAutomaticAfterAbandon(t *testing.T) {
	b := autoBench(t)
	b.f.set("auditeur", runner.Result{IsError: true, Text: "x"})
	b.drain()
	if err := b.e.RetryAudit(1); err != nil {
		t.Fatal(err)
	}
	b.drain()
	b.advance(30 * 24 * time.Hour)
	b.drain() // arrêté : aucun nouvel audit
	if a := b.lastAudit(t); a.ID != 1 || a.State != store.AuditFailed || len(b.f.all()) != 4 {
		t.Fatalf("%+v %d", a, len(b.f.all()))
	}
	if err := b.e.StartAudit(1); !errors.Is(err, engine.ErrAuditOpen) {
		t.Fatal(err)
	}
	if err := b.e.AbandonAudit(1); err != nil {
		t.Fatal(err)
	}
	b.f.set("auditeur", audited())
	b.advance(engine.AuditInterval - time.Second)
	b.drain()
	if b.lastAudit(t).ID != 1 {
		t.Fatal("parti moins de 7 jours après l'abandon")
	}
	b.advance(time.Second)
	b.drain()
	if a := b.lastAudit(t); a.ID != 2 || a.State != store.AuditDone {
		t.Fatalf("%+v", a)
	}
	for _, err := range []error{b.e.RetryAudit(1), b.e.AbandonAudit(1)} {
		if !errors.Is(err, engine.ErrAuditNotFailed) {
			t.Error(err)
		}
	}
}

func TestAuditAutomaticNeedsEmptyBoard(t *testing.T) {
	for name, set := range map[string]func(*store.Ticket){
		"backlog":  func(x *store.Ticket) { x.State = "failed" },
		"en pause": func(x *store.Ticket) { x.Paused = true },
		"intégration": func(x *store.Ticket) {
			x.Step, x.State = "integration", "failed"
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := autoBench(t)
			tk := b.ticket(t, "feature", "A")
			b.s.UpdateTicket(tk.ID, set)
			b.drain()
			if _, ok, _ := b.s.LastAudit(1); ok {
				t.Fatal("audit parti sur un tableau occupé")
			}
		})
	}
	b := autoBench(t)
	b.proposal(t, "en attente")
	done := b.ticket(t, "bug", "fini")
	b.s.UpdateTicket(done.ID, func(x *store.Ticket) { x.Step = "termine" })
	b.drain()
	if b.auditCount(t) != 1 {
		t.Fatal("une proposition ou un ticket terminé ne bloque pas")
	}
}

func TestAuditAutomaticRefusals(t *testing.T) {
	// Projet ordinaire : ni automatique, ni à la demande.
	b := newBench(t)
	b.drain()
	if err := b.e.StartAudit(1); !errors.Is(err, engine.ErrAuditNotNewton) {
		t.Fatal(err)
	}
	if err := b.e.StartAudit(99); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if _, ok, _ := b.s.OpenAudit(); ok || len(b.f.all()) != 0 {
		t.Fatal("audit sur un projet ordinaire")
	}
	// NoAutoAudit.
	b = auditBench(t)
	b.drain()
	if _, ok, _ := b.s.LastAudit(1); ok {
		t.Fatal("audit automatique malgré NoAutoAudit")
	}
	// Sans abonnement utilisable, l'audit automatique n'est pas créé.
	b = autoBench(t)
	b.s.SetWeights(1, map[int64]int{1: 0})
	b.drain()
	if _, ok, _ := b.s.LastAudit(1); ok {
		t.Fatal("audit créé sans abonnement")
	}
}

// Le bouton marche même si le tableau n'est pas vide.
func TestAuditOnDemandWithBusyBoard(t *testing.T) {
	b := auditBench(t)
	b.f.set("auditeur", audited())
	tk := b.ticket(t, "feature", "A")
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true })
	b.start(t)
	b.drain()
	if b.auditCount(t) != 1 {
		t.Fatal(b.auditCount(t))
	}
}
