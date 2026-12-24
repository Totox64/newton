package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// The progress of a split realisation survives closing and reopening the database.
func TestStepsSurviveReopening(t *testing.T) {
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
	if tk.StepsTotal != 0 || tk.StepsDone != 0 {
		t.Fatal(tk.StepsTotal, tk.StepsDone)
	}
	for _, want := range [][2]int{{12, 0}, {12, 4}} {
		if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.StepsTotal, x.StepsDone = want[0], want[1] }); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	if s, err = OpenSeededForTest(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.Ticket(tk.ID); err != nil || got.StepsTotal != 12 || got.StepsDone != 4 {
		t.Fatal(got.StepsTotal, got.StepsDone, err)
	}
}

// A ticket in progress at update time has no step count, so it keeps a single run.
func TestMigration033LeavesStepsEmpty(t *testing.T) {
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
		`INSERT INTO tickets (project_id, kind, title, description, created_at, step) VALUES (1,'bug','t','d','x','developpement')`,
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
	if err != nil || len(ts) != 1 || ts[0].Title != "t" || ts[0].StepsTotal != 0 || ts[0].StepsDone != 0 {
		t.Fatalf("%+v %v", ts, err)
	}
}

// ReplaceSection rewrites the current pass without archiving it.
func TestReplaceSectionKeepsOnePass(t *testing.T) {
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.CreateProject("p", "u", "main")
	tk, err := s.CreateTicket(1, "feature", "t", "d")
	if err != nil {
		t.Fatal(err)
	}
	// It creates the part when there is none.
	if err := s.ReplaceSection(tk.ID, "spec", "SPEC"); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Sections(tk.ID); m["spec"] != "SPEC" {
		t.Fatal(m)
	}
	for _, write := range []error{
		s.PutSection(tk.ID, "developpement", "UN"),
		s.ReplaceSection(tk.ID, "developpement", "UN ET DEUX"),
		s.PutSection(tk.ID, "developpement", "CORRECTION"),
	} {
		if write != nil {
			t.Fatal(write)
		}
	}
	passes, err := s.Passes(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p := passes["developpement"]; len(p) != 2 || p[0].Content != "UN ET DEUX" || p[1].Content != "CORRECTION" {
		t.Fatalf("%+v", p)
	}
}
