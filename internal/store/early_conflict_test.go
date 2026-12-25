package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func TestMigration037KeepsLaunchesAndReturns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	const before = 36
	for _, m := range migrations[:before] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		fmt.Sprintf(`PRAGMA user_version = %d`, before),
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','tok','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO runs (project_id, ticket_id, subscription_id, agent, model, status, started_at) VALUES (1,1,1,'developpeur','opus','done','x')`,
		`INSERT INTO run_launches (run_id, cause, motive) VALUES (1,'conflit','normal')`,
		`INSERT INTO ticket_returns (id, ticket_id, origin, run_id, at) VALUES (7,1,'conflit',1,'2026-12-20T10:00:00Z')`,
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
	if r, err := s.Run(1); err != nil || r.Cause != CauseConflict || r.Motive != MotiveNormal {
		t.Fatalf("%v %+v", err, r)
	}
	rs, err := s.Returns(1)
	if err != nil || len(rs) != 1 || rs[0].ID != 7 || rs[0].Origin != ReturnConflit || rs[0].RunID != 1 || rs[0].At.IsZero() {
		t.Fatalf("%v %+v", err, rs)
	}
	var indexes int
	s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'ticket_returns'
		AND name IN ('ticket_returns_ticket', 'ticket_returns_at')`).Scan(&indexes)
	if indexes != 2 {
		t.Fatal("index perdus :", indexes)
	}
}

func TestEarlyConflictValuesAreAccepted(t *testing.T) {
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, _ := s.CreateProject("p", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	if CauseEarlyConflict != ReturnEarlyConflict {
		t.Fatal("« tokens --par cause » range un retour dans le groupe qui porte le nom de son origine")
	}
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.Cause, x.Motive = CauseEarlyConflict, MotiveNormal }); err != nil {
		t.Fatal(err)
	}
	if r, err := s.StartRun(tk.ID, sub.ID, "developpeur", "opus"); err != nil || r.Cause != CauseEarlyConflict {
		t.Fatalf("%v %+v", err, r)
	}
	if err := s.AddReturn(tk.ID, ReturnEarlyConflict, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.AddReturn(tk.ID, "autre chose", 0); err == nil {
		t.Fatal("origine hors liste acceptée")
	}
}

func TestHeldAgentAndCauseSurviveUpdates(t *testing.T) {
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	if tk.HeldAgent != "" || tk.HeldCause != "" {
		t.Fatalf("%+v", tk)
	}
	s.UpdateTicket(tk.ID, func(x *Ticket) { x.HeldAgent, x.HeldCause = "testeur", CauseFirst })
	s.UpdateTicket(tk.ID, func(x *Ticket) { x.State = "failed" })
	if got, _ := s.Ticket(tk.ID); got.HeldAgent != "testeur" || got.HeldCause != CauseFirst {
		t.Fatalf("%+v", got)
	}
	s.UpdateTicket(tk.ID, func(x *Ticket) { x.HeldAgent, x.HeldCause = "", "" })
	if got, _ := s.Ticket(tk.ID); got.HeldAgent != "" || got.HeldCause != "" {
		t.Fatalf("%+v", got)
	}
}
