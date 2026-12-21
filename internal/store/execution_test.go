package store_test

import (
	"testing"

	"newton/internal/store"
)

func TestProjectRun(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	r, err := s.StartProjectRun(p.ID, 1, "eclaireur", "haiku")
	if err != nil {
		t.Fatal(err)
	}
	s.FinishRun(r.ID, "done", store.RunOutcome{CostUSD: 0.01})
	got, err := s.Run(r.ID)
	if err != nil || got.TicketID != 0 || got.ProjectID != p.ID || got.Agent != "eclaireur" || got.Status != "done" {
		t.Fatalf("%+v %v", got, err)
	}
	tr, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	if got, _ := s.Run(tr.ID); got.ProjectID != p.ID || got.TicketID != tk.ID {
		t.Fatalf("%+v", got)
	}
	if runs, _ := s.RunsByTicket(tk.ID); len(runs) != 1 {
		t.Fatal(len(runs))
	}
}

func TestLaunchSheet(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	if ok, err := s.ClaimLaunch(p.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, _ := s.ClaimLaunch(p.ID); ok {
		t.Fatal("prise deux fois")
	}
	if p, _ := s.Project(p.ID); p.LaunchState != "running" {
		t.Fatal(p.LaunchState)
	}
	if err := s.SetLaunch(p.ID, "done", "## Démarrer\n\nmake run", ""); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Project(p.ID)
	if got.LaunchState != "done" || got.LaunchSheet != "## Démarrer\n\nmake run" || got.LaunchUpdatedAt.IsZero() {
		t.Fatalf("%+v", got)
	}
	if ok, _ := s.ClaimLaunch(p.ID); ok {
		t.Fatal("fiche écrite reprise")
	}
	s.SetLaunch(p.ID, "failed", got.LaunchSheet, "délai dépassé")
	if got, _ := s.Project(p.ID); got.LaunchError != "délai dépassé" || got.LaunchSheet == "" {
		t.Fatalf("%+v", got)
	}
	if ok, _ := s.ClaimLaunch(p.ID); !ok {
		t.Fatal("un échec doit pouvoir être repris")
	}
	// Pendant l'écriture, une demande de refaire la fiche ne lance pas un second Éclaireur.
	s.ResetLaunch(p.ID)
	if got, _ := s.Project(p.ID); got.LaunchState != "running" {
		t.Fatal(got.LaunchState)
	}
	s.SetLaunch(p.ID, "done", "fiche", "")
	s.ResetLaunch(p.ID)
	if got, _ := s.Project(p.ID); got.LaunchState != "" || got.LaunchSheet != "fiche" {
		t.Fatalf("%+v", got)
	}
}

func TestPortsInUse(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	for i, c := range []struct {
		step     string
		archived bool
	}{{"developpement", false}, {"termine", false}, {"recette", true}} {
		tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.Archived, x.PortBase = c.step, c.archived, 20000+10*i })
	}
	got, err := s.PortsInUse()
	if err != nil || len(got) != 1 || !got[20000] {
		t.Fatal(got, err)
	}
	if tk, _ := s.Ticket(1); tk.PortBase != 20000 {
		t.Fatal(tk.PortBase)
	}
}

func TestInterruptRunningResetsLaunch(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.ClaimLaunch(p.ID)
	s.InterruptRunning()
	if got, _ := s.Project(p.ID); got.LaunchState != "" {
		t.Fatal(got.LaunchState)
	}
}

func TestCorrectLaunch(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.ClaimLaunch(p.ID)
	if err := s.CorrectLaunch(p.ID, "corrigée"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Project(p.ID)
	if got.LaunchState != "running" || got.LaunchSheet != "corrigée" {
		t.Fatalf("%+v", got)
	}
	s.ResetLaunch(p.ID)
	if ok, _ := s.ClaimLaunch(p.ID); ok {
		t.Fatal("second Éclaireur pris pendant l'exécution")
	}
	for _, from := range []string{"done", "failed", ""} {
		s.SetLaunch(p.ID, from, "ancienne", "erreur")
		if err := s.CorrectLaunch(p.ID, "nouvelle"); err != nil {
			t.Fatal(err)
		}
		got, _ := s.Project(p.ID)
		if got.LaunchState != "done" || got.LaunchSheet != "nouvelle" || got.LaunchError != "" {
			t.Fatalf("depuis %q : %+v", from, got)
		}
	}
}

func TestRunsByProject(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	q, _ := s.CreateProject("q", "u", "main")
	sub, _ := s.CreateSubscription("a", "t")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	s.StartRun(tk.ID, sub.ID, "analyste", "m")
	s.StartProjectRun(q.ID, sub.ID, "eclaireur", "m")
	r, _ := s.StartProjectRun(p.ID, sub.ID, "eclaireur", "m")
	runs, err := s.RunsByProject(p.ID)
	if err != nil || len(runs) != 1 || runs[0].ID != r.ID {
		t.Fatalf("%+v %v", runs, err)
	}
}
