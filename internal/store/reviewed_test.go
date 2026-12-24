package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// The reviewed commit survives closing and reopening the database.
func TestReviewedSHASurvivesReopening(t *testing.T) {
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
	if tk.ReviewedSHA != "" {
		t.Fatal(tk.ReviewedSHA)
	}
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.ReviewedSHA = "abc123" }); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = OpenSeededForTest(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.Ticket(tk.ID); err != nil || got.ReviewedSHA != "abc123" {
		t.Fatal(got.ReviewedSHA, err)
	}
}

// A ticket in progress at update time has no reviewed commit, so its next review is a full one.
func TestMigration031LeavesReviewedSHAEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:30] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 30`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at, step) VALUES (1,'bug','t','d','x','revue')`,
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
	if err != nil || len(ts) != 1 || ts[0].Title != "t" || ts[0].Step != "revue" || ts[0].ReviewedSHA != "" {
		t.Fatalf("%+v %v", ts, err)
	}
}
