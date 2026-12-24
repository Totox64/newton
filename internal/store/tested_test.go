package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// The tested commit survives closing and reopening the database.
func TestTestedSHASurvivesReopening(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	s, err := OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	s.CreateProject("p", "u", "main")
	tk, err := s.CreateTicket(1, "feature", "t", "d")
	if err != nil {
		t.Fatal(err)
	}
	if tk.TestedSHA != "" {
		t.Fatal(tk.TestedSHA)
	}
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.TestedSHA = "abc123" }); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = OpenSeededForTest(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.Ticket(tk.ID); err != nil || got.TestedSHA != "abc123" || got.ReviewedSHA != "" {
		t.Fatal(got.TestedSHA, got.ReviewedSHA, err)
	}
}

// A ticket in progress at update time has no tested commit, so its next recette is a full one.
func TestMigration033LeavesTestedSHAEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:32] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 32`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at, step) VALUES (1,'bug','t','d','x','recette')`,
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
	ts, err := s.TicketsByProject(1)
	if err != nil || len(ts) != 1 || ts[0].Title != "t" || ts[0].Step != "recette" || ts[0].TestedSHA != "" {
		t.Fatalf("%+v %v", ts, err)
	}
}
