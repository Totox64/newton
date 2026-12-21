package engine_test

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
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
	b.e.Tick(t.Context())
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
	b.e.Tick(t.Context())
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
