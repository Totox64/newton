package store_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"newton/internal/store"
)

func open(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenIsIdempotentAndPrivate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "newton.db")
	a, err := store.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	a.CreateProject("p", "u", "main")
	a.Close()
	b, err := store.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if ps, _ := b.Projects(); len(ps) != 1 {
		t.Fatal(len(ps))
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}
}

func TestDuplicateNames(t *testing.T) {
	s := open(t)
	s.CreateProject("p", "u", "main")
	if _, err := s.CreateProject("p", "u2", "main"); !errors.Is(err, store.ErrDuplicate) {
		t.Fatal(err)
	}
	s.CreateSubscription("a", "tok")
	if _, err := s.CreateSubscription("a", "tok2"); !errors.Is(err, store.ErrDuplicate) {
		t.Fatal(err)
	}
}

func TestTicketLifecycleAndClaim(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	if _, err := s.CreateTicket(p.ID, "tache", "t", "d"); err == nil {
		t.Fatal("type invalide accepté")
	}
	tk, err := s.CreateTicket(p.ID, "feature", "Filtre", "desc")
	if err != nil {
		t.Fatal(err)
	}
	if tk.Step != "backlog" || tk.State != "idle" || tk.Title != "Filtre" || tk.Description != "desc" || tk.Kind != "feature" {
		t.Fatalf("%+v", tk)
	}
	ok, _ := s.Claim(tk.ID, "idle", "failed")
	if !ok {
		t.Fatal("premier claim refusé")
	}
	ok, _ = s.Claim(tk.ID, "idle", "failed")
	if ok {
		t.Fatal("second claim accepté")
	}
	if got, _ := s.Ticket(tk.ID); got.State != "running" {
		t.Fatal(got.State)
	}
	if _, err := s.Ticket(999); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if list, _ := s.TicketsByProject(p.ID); len(list) != 1 || list[0].ID != tk.ID {
		t.Fatalf("%+v", list)
	}
}

func TestSetTicket(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	if err := s.SetTicket(tk.ID, "specification", "failed", "newton/1-t", "boum"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Ticket(tk.ID)
	if got.Step != "specification" || got.State != "failed" || got.Branch != "newton/1-t" || got.Error != "boum" {
		t.Fatalf("%+v", got)
	}
}

func TestSectionsUpsert(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	s.PutSection(tk.ID, "spec", "v1")
	s.PutSection(tk.ID, "spec", "v2")
	if m, _ := s.Sections(tk.ID); len(m) != 1 || m["spec"] != "v2" {
		t.Fatalf("%v", m)
	}
	if err := s.PutSection(tk.ID, "autre", "x"); err == nil {
		t.Fatal("partie invalide acceptée")
	}
}

func TestRunOutcomeAndQuota(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	r, err := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	if err != nil || r.Status != "running" {
		t.Fatal(r, err)
	}
	s.FinishRun(r.ID, "done", store.RunOutcome{SessionID: "s1", DurationMS: 5672, InputTokens: 4, OutputTokens: 115, CostUSD: 0.0027})
	got, _ := s.Run(r.ID)
	if got.Status != "done" || got.SessionID != "s1" || got.OutputTokens != 115 || got.CostUSD != 0.0027 || got.Agent != "analyste" || got.Model != "opus" {
		t.Fatalf("%+v", got)
	}
	if runs, _ := s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].ID != r.ID {
		t.Fatalf("%+v", runs)
	}
	s.UpdateQuota(sub.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.05, FiveHourResetsAt: 1797810000})
	g, _ := s.Subscription(sub.ID)
	if g.FiveHourUtil != 0.05 || g.FiveHourResetsAt != 1797810000 || g.QuotaStatus != "allowed" || g.Token != "tok" {
		t.Fatalf("%+v", g)
	}
	if subs, _ := s.Subscriptions(); len(subs) != 1 || subs[0].Name != "a" {
		t.Fatalf("%+v", subs)
	}
}

// Review Focus 2 : Newton redémarré pendant une exécution.
func TestInterruptRunning(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	s.Claim(tk.ID, "idle")
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	n, err := s.InterruptRunning()
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if g, _ := s.Run(r.ID); g.Status != "interrupted" {
		t.Fatal(g.Status)
	}
	g, _ := s.Ticket(tk.ID)
	if g.State != "failed" || g.Error != "interrompu par un redémarrage de Newton" {
		t.Fatalf("%+v", g)
	}
	if n, _ := s.InterruptRunning(); n != 0 {
		t.Fatal("second passage :", n)
	}
}

func TestQuestionRoundTrip(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	if _, ok, _ := s.OpenQuestion(tk.ID); ok {
		t.Fatal("question fantôme")
	}
	q, _ := s.AskQuestion(tk.ID, r.ID, "15 minutes ?")
	if g, ok, _ := s.OpenQuestion(tk.ID); !ok || g.Text != "15 minutes ?" || g.RunID != r.ID {
		t.Fatalf("%+v", g)
	}
	s.AnswerQuestion(q.ID, "oui")
	if _, ok, _ := s.OpenQuestion(tk.ID); ok {
		t.Fatal("question encore ouverte")
	}
}
