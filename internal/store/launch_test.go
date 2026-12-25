package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// A database at version 35 moves on: its runs have no known cause nor motive, and nothing is guessed.
func TestMigration036(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:35] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 35`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','tok','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at)
			VALUES (1, 1, 1, 'developpeur', 'opus', 'done', '2026-12-01T00:00:00Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Run(1)
	if err != nil || r.Cause != CauseUnknown || r.Motive != MotiveUnknown {
		t.Fatalf("%v %+v", err, r)
	}
	if tk, err := s.Ticket(1); err != nil || tk.Cause != "" || tk.Motive != "" {
		t.Fatalf("%v %+v", err, tk)
	}
}

func TestRunCopiesTheLaunchOfItsTicket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	s, err := OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, _ := s.CreateProject("p", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")

	// A ticket whose cycle is not known gives an unknown cause, never an empty one.
	old, err := s.StartRun(tk.ID, sub.ID, "developpeur", "opus")
	if err != nil || old.Cause != CauseUnknown || old.Motive != MotiveUnknown {
		t.Fatalf("%v %+v", err, old)
	}

	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.Cause, x.Motive = CauseConflict, MotiveQuestion }); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = OpenSeededForTest(path); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Ticket(tk.ID); got.Cause != CauseConflict || got.Motive != MotiveQuestion {
		t.Fatalf("%+v", got)
	}
	r, err := s.StartRun(tk.ID, sub.ID, "developpeur", "opus")
	if err != nil || r.Cause != CauseConflict || r.Motive != MotiveQuestion {
		t.Fatalf("%v %+v", err, r)
	}
	// What happens to the ticket or to the run afterwards changes nothing.
	s.UpdateTicket(tk.ID, func(x *Ticket) { x.Cause, x.Motive = CauseTester, MotiveRetry })
	if err := s.FinishRun(r.ID, "done", RunOutcome{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Run(r.ID); got.Cause != CauseConflict || got.Motive != MotiveQuestion {
		t.Fatalf("%+v", got)
	}
}

// The lists of causes and motives are closed by the database itself.
func TestLaunchValuesAreChecked(t *testing.T) {
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, _ := s.CreateProject("p", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	r, err := s.StartProjectRun(p.ID, sub.ID, "eclaireur", "haiku")
	if err != nil {
		t.Fatal(err)
	}
	for _, cause := range []string{CauseFirst, CauseReviewer, CauseTester, CauseCI, CauseConflict, CauseUser, CauseChange, CauseNoTicket, CauseUnknown} {
		if _, err := s.db.Exec(`UPDATE run_launches SET cause = ? WHERE run_id = ?`, cause, r.ID); err != nil {
			t.Error(cause, err)
		}
	}
	for _, motive := range []string{MotiveNormal, MotiveQuestion, MotiveRetry, MotiveResume, MotiveUnknown} {
		if _, err := s.db.Exec(`UPDATE run_launches SET motive = ? WHERE run_id = ?`, motive, r.ID); err != nil {
			t.Error(motive, err)
		}
	}
	for _, column := range []string{"cause", "motive"} {
		if _, err := s.db.Exec(`UPDATE run_launches SET `+column+` = 'La CI a échoué' WHERE run_id = ?`, r.ID); err == nil {
			t.Error(column, ": valeur hors liste acceptée")
		}
	}
}

// Runs without a ticket: their motive comes from how the previous run of the same agent on the project ended.
func TestProjectRunLaunch(t *testing.T) {
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, _ := s.CreateProject("p", "u", "main")
	other, _ := s.CreateProject("q", "v", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	for _, agent := range []string{"eclaireur", "auditeur"} {
		previous := ""
		for _, c := range []struct{ motive, ends string }{
			{MotiveNormal, "done"}, {MotiveNormal, "failed"}, {MotiveRetry, "quota"}, {MotiveResume, "interrupted"}, {MotiveResume, "done"}, {MotiveNormal, "failed"},
		} {
			r, err := s.StartProjectRun(p.ID, sub.ID, agent, "opus")
			if err != nil || r.Cause != CauseNoTicket || r.Motive != c.motive {
				t.Fatalf("%s après %q : %v %+v", agent, previous, err, r)
			}
			s.FinishRun(r.ID, c.ends, RunOutcome{})
			previous = c.ends
		}
		if r, _ := s.StartProjectRun(other.ID, sub.ID, agent, "opus"); r.Motive != MotiveNormal {
			t.Fatalf("un autre projet : %+v", r)
		}
	}
}

// The failed run of an abandoned audit is not retried by the next audit.
func TestProjectRunLaunchAfterAnAbandonedAudit(t *testing.T) {
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, _ := s.CreateProject("p", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	a, _, err := s.CreateAudit(p.ID, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r, _ := s.StartProjectRun(p.ID, sub.ID, "auditeur", "opus")
	s.AddAuditRun(a.ID, r.ID, PassFiabilite)
	s.FinishRun(r.ID, "failed", RunOutcome{})
	s.ClaimAudit(a.ID)
	s.FailPass(a.ID, "x", false, time.Now())
	if ok, err := s.AbandonAudit(a.ID, time.Now()); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if next, _ := s.StartProjectRun(p.ID, sub.ID, "auditeur", "opus"); next.Motive != MotiveNormal {
		t.Fatalf("%+v", next)
	}
}

// A brutal stop: only the tickets whose agent was running restart with the resume motive.
func TestInterruptRunningMarksTheResume(t *testing.T) {
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, _ := s.CreateProject("p", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	running, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	integrating, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	for _, id := range []int64{running.ID, integrating.ID} {
		s.UpdateTicket(id, func(x *Ticket) { x.Cause, x.Motive, x.State = CauseConflict, MotiveNormal, "running" })
	}
	cut, _ := s.StartRun(running.ID, sub.ID, "developpeur", "opus")
	s.StartProjectRun(p.ID, sub.ID, "eclaireur", "haiku")
	if n, err := s.InterruptRunning(); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if tk, _ := s.Ticket(running.ID); tk.Motive != MotiveResume || tk.Cause != CauseConflict {
		t.Fatalf("%+v", tk)
	}
	if tk, _ := s.Ticket(integrating.ID); tk.Motive != MotiveNormal {
		t.Fatalf("%+v", tk)
	}
	if r, _ := s.Run(cut.ID); r.Motive != MotiveNormal {
		t.Fatalf("l'exécution coupée garde son motif : %+v", r)
	}
}
