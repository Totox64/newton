package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func TestMigration026KeepsRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:25] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 25`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','tok','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, cost_usd, started_at)
			VALUES (1,1,1,'testeur','opus','failed',0,'x'), (1,1,1,'testeur','opus','done',0.7,'x')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runs, err := s.RunsByTicket(1)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	for _, r := range runs {
		got += fmt.Sprintf("%s %v %q;", r.Status, r.CostUSD, r.CostKind)
	}
	if got != `failed 0 "";done 0.7 "";` {
		t.Fatal(got)
	}
}

func partialFixture(t *testing.T) (*Store, int64, int64) {
	t.Helper()
	s := openStore(t, filepath.Join(t.TempDir(), "newton.db"))
	p, _ := s.CreateProject("p", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	tk, err := s.CreateTicket(p.ID, "bug", "t", "d")
	if err != nil {
		t.Fatal(err)
	}
	return s, tk.ID, sub.ID
}

func TestCostKindWrittenAndRead(t *testing.T) {
	s, tk, sub := partialFixture(t)
	for _, o := range []RunOutcome{{CostUSD: 0.5, SessionID: "s"}, {CostKind: CostUnknown, SessionID: "s"}, {CostUSD: 0.3, CostKind: CostMinimum, SessionID: "m"}} {
		r, err := s.StartRun(tk, sub, "testeur", "opus")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRun(r.ID, "failed", o); err != nil {
			t.Fatal(err)
		}
		got, err := s.Run(r.ID)
		if err != nil || got.CostKind != o.CostKind || got.CostUSD != o.CostUSD {
			t.Fatal(got, err)
		}
	}
	// A run of unknown cost says nothing about the session's total.
	if usd, err := s.SessionCost(tk, "s"); err != nil || usd != 0.5 {
		t.Fatal(usd, err)
	}
}

// Newton was killed: what the running run consumed is lost, not free.
func TestInterruptRunningMarksCostUnknown(t *testing.T) {
	s, tk, sub := partialFixture(t)
	done, _ := s.StartRun(tk, sub, "testeur", "opus")
	if err := s.FinishRun(done.ID, "done", RunOutcome{CostUSD: 0.5}); err != nil {
		t.Fatal(err)
	}
	cut, _ := s.StartRun(tk, sub, "testeur", "opus")
	if n, err := s.InterruptRunning(); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	a, _ := s.Run(done.ID)
	b, _ := s.Run(cut.ID)
	if a.CostKind != "" || b.CostKind != CostUnknown || b.Status != "interrupted" {
		t.Fatalf("%+v %+v", a, b)
	}
}
