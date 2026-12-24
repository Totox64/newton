package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// costRun pose une exécution terminée d'une session, avec son coût propre et le cumul rendu par le CLI.
func costRun(t *testing.T, s *Store, ticket int64, session string, own, total float64) {
	t.Helper()
	r, err := s.StartRun(ticket, 1, "analyste", "opus")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(r.ID, "done", RunOutcome{SessionID: session, CostUSD: own, SessionCostUSD: total}); err != nil {
		t.Fatal(err)
	}
}

func sessionCost(t *testing.T, s *Store, ticket int64, session string) float64 {
	t.Helper()
	got, err := s.SessionCost(ticket, session)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSessionCost(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "newton.db"))
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	a, _ := s.CreateTicket(p.ID, "bug", "a", "d")
	b, _ := s.CreateTicket(p.ID, "bug", "b", "d")

	if got := sessionCost(t, s, a.ID, "s"); got != 0 {
		t.Fatal("sans exécution :", got)
	}
	// Exécution d'avant la correction : pas de cumul gardé, son coût en est un.
	costRun(t, s, a.ID, "s", 0.6, 0)
	if got := sessionCost(t, s, a.ID, "s"); got != 0.6 {
		t.Fatal("ancienne exécution :", got)
	}
	// Le cumul gardé est rendu, pas le coût propre.
	costRun(t, s, a.ID, "s", 0.1, 0.7)
	if got := sessionCost(t, s, a.ID, "s"); got != 0.7 {
		t.Fatal("cumul gardé :", got)
	}
	// Une exécution sans coût est sautée.
	costRun(t, s, a.ID, "s", 0, 0)
	if got := sessionCost(t, s, a.ID, "s"); got != 0.7 {
		t.Fatal("exécution à 0 $ :", got)
	}
	// Le dernier cumul fait foi, même plus bas que le précédent.
	costRun(t, s, a.ID, "s", 0.2, 0.2)
	if got := sessionCost(t, s, a.ID, "s"); got != 0.2 {
		t.Fatal("dernier cumul :", got)
	}
	costRun(t, s, a.ID, "autre", 5, 5)
	costRun(t, s, b.ID, "s", 9, 9)
	if got := sessionCost(t, s, a.ID, "s"); got != 0.2 {
		t.Fatal("autre session ou autre ticket :", got)
	}
}

// Une base en version 17 reçoit la table des cumuls sans que ses exécutions changent.
func TestMigration018KeepsRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:17] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 17`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','tok','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, session_id, cost_usd, started_at)
			VALUES (1,1,1,'analyste','opus','done','s',0.7,'x')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	dump := func(db *sql.DB) string {
		rows, err := db.Query(`SELECT * FROM runs ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		var out string
		for rows.Next() {
			vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			out += fmt.Sprintln(vals...)
		}
		return out
	}
	before := dump(db)
	db.Close()

	s := openStore(t, path)
	if after := dump(s.db); after != before {
		t.Fatalf("exécutions changées :\n%s\n%s", before, after)
	}
	if got := sessionCost(t, s, 1, "s"); got != 0.7 {
		t.Fatal(got)
	}
	fresh := openFresh(t, filepath.Join(t.TempDir(), "neuve.db"))
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schémas différents :\n%v\n%v", a, b)
	}
}
