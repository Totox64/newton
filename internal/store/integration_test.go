package store_test

import (
	"testing"

	"newton/internal/store"
)

func TestIntegrationFieldsRoundTrip(t *testing.T) {
	s := open(t)
	s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(1, "feature", "t", "d")
	want := store.Ticket{}
	got, err := s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.PRNumber, x.PRURL, x.CISince = 7, "https://github.com/a/b/pull/7", 1797800000
		x.CIFix, x.FixBase, x.CIFailures, x.CISignature = true, "abc", 2, "test, lint"
		x.CIPending, x.CIApproved, x.FeedbackFrom = "h1", "h0", "ci"
		want = *x
	})
	if err != nil {
		t.Fatal(err)
	}
	read, _ := s.Ticket(tk.ID)
	for _, x := range []store.Ticket{got, read} {
		if x.PRNumber != 7 || x.PRURL != want.PRURL || x.CISince != 1797800000 || !x.CIFix || x.FixBase != "abc" ||
			x.CIFailures != 2 || x.CISignature != "test, lint" || x.CIPending != "h1" || x.CIApproved != "h0" || x.FeedbackFrom != "ci" {
			t.Fatalf("%+v", x)
		}
	}
}

func TestMergeMethod(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	if p.MergeMethod != "squash" {
		t.Fatal(p.MergeMethod)
	}
	if err := s.SetMergeMethod(p.ID, "merge"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMergeMethod(p.ID, "fusion"); err == nil {
		t.Fatal("méthode inconnue acceptée")
	}
	if p, _ = s.Project(p.ID); p.MergeMethod != "merge" {
		t.Fatal(p.MergeMethod)
	}
}

func TestNoCI(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	if p.NoCI {
		t.Fatal("sans CI par défaut")
	}
	s.SetNoCI(p.ID, true)
	if p, _ = s.Project(p.ID); !p.NoCI {
		t.Fatal("drapeau non gardé")
	}
	s.SetNoCI(p.ID, false)
	if p, _ = s.Project(p.ID); p.NoCI {
		t.Fatal("drapeau non retiré")
	}
}

func TestLastVerdict(t *testing.T) {
	s := open(t)
	s.CreateProject("p", "u", "main")
	s.CreateSubscription("perso", "tok")
	tk, _ := s.CreateTicket(1, "feature", "t", "d")
	if v, err := s.LastVerdict(tk.ID, "testeur"); err != nil || v != "" {
		t.Fatal(v, err)
	}
	for _, v := range []string{"ok", "retour"} {
		r, _ := s.StartRun(tk.ID, 1, "testeur", "sonnet")
		s.FinishRun(r.ID, "done", store.RunOutcome{Verdict: v})
	}
	r, _ := s.StartRun(tk.ID, 1, "testeur", "sonnet")
	s.FinishRun(r.ID, "failed", store.RunOutcome{Error: "x"})
	r, _ = s.StartRun(tk.ID, 1, "relecteur", "opus")
	s.FinishRun(r.ID, "done", store.RunOutcome{Verdict: "ok"})
	if v, _ := s.LastVerdict(tk.ID, "testeur"); v != "retour" {
		t.Fatal(v)
	}
	if run, _ := s.Run(r.ID); run.Verdict != "ok" {
		t.Fatal(run.Verdict)
	}
}

func TestArchivedWithBranch(t *testing.T) {
	s := open(t)
	s.CreateProject("p", "u", "main")
	a, _ := s.CreateTicket(1, "feature", "a", "d")
	b, _ := s.CreateTicket(1, "feature", "b", "d")
	c, _ := s.CreateTicket(1, "feature", "c", "d")
	s.UpdateTicket(a.ID, func(x *store.Ticket) { x.Archived, x.Branch = true, "newton/1-a" })
	s.UpdateTicket(b.ID, func(x *store.Ticket) { x.Archived = true })
	s.UpdateTicket(c.ID, func(x *store.Ticket) { x.Branch = "newton/3-c" })
	got, err := s.ArchivedWithBranch()
	if err != nil || len(got) != 1 || got[0].ID != a.ID {
		t.Fatal(got, err)
	}
}

func TestInIntegration(t *testing.T) {
	s := open(t)
	s.CreateProject("p", "u", "main")
	a, _ := s.CreateTicket(1, "feature", "a", "d")
	b, _ := s.CreateTicket(1, "feature", "b", "d")
	s.CreateTicket(1, "feature", "c", "d")
	s.UpdateTicket(a.ID, func(x *store.Ticket) { x.Step = "integration" })
	s.UpdateTicket(b.ID, func(x *store.Ticket) { x.Step, x.Archived = "integration", true })
	got, err := s.InIntegration()
	if err != nil || len(got) != 1 || got[0].ID != a.ID {
		t.Fatal(got, err)
	}
}
