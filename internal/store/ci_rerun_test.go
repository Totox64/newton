package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
)

var rerunEvents = []string{"relance_ci", "relance_ci_verte", "relance_ci_echec", "relance_ci_impossible"}

// A version 31 database keeps its events and tickets and accepts the CI rerun kinds; the list of kinds stays closed.
func TestMigration032AddsCIRerun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:31] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 31`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p', 'u', 'main', '2026-12-01T00:00:00Z')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at, position) VALUES (1, 'bug', 'ancien ticket', '', '2026-12-01T00:00:00Z', 1)`,
		`INSERT INTO events (at, kind, message) VALUES ('2026-12-01T00:00:00Z', 'attente_inactive', 'ancien')`,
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
	for _, kind := range rerunEvents {
		if err := s.AddEvent(Event{Kind: kind, Message: "nouveau"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddEvent(Event{Kind: "inconnu", Message: "x"}); err == nil {
		t.Error("type inconnu accepté")
	}
	evs, err := s.Events()
	if err != nil || len(evs) != 5 || evs[0].Message != "ancien" {
		t.Fatalf("%+v %v", evs, err)
	}
	tk, err := s.Ticket(1)
	if err != nil || tk.Title != "ancien ticket" || tk.CIRerunSHA != "" || tk.CIRerunChecks != "" {
		t.Fatalf("%+v %v", tk, err)
	}
	fresh, err := Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); !slices.Equal(a, b) {
		t.Fatalf("schémas différents :\n%v\n---\n%v", a, b)
	}
	if got := []string{EventRelanceCI, EventRelanceCIVerte, EventRelanceCIEchec, EventRelanceCIImpossible}; !slices.Equal(got, rerunEvents) {
		t.Fatal(got)
	}
}

func TestCIRerunFieldsSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	s, err := OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject("p", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	tk, err := s.CreateTicket(p.ID, "bug", "t", "")
	if err != nil {
		t.Fatal(err)
	}
	list := []CIRerunCheck{{Name: "test", Link: "https://x/actions/runs/9/job/1"}, {Name: "lint", Link: "l2"}}
	checks := NewCIRerunChecks(list)
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.CIRerunSHA, x.CIRerunChecks = "abc", checks }); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = OpenSeededForTest(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Ticket(tk.ID)
	if err != nil || got.CIRerunSHA != "abc" || !slices.Equal(got.CIRerunChecks.List(), list) {
		t.Fatalf("%+v %v", got, err)
	}
	got, err = s.UpdateTicket(tk.ID, func(x *Ticket) { x.CIRerunChecks = NewCIRerunChecks(nil) })
	if err != nil {
		t.Fatal(err)
	}
	if got, err = s.Ticket(tk.ID); err != nil || got.CIRerunSHA != "abc" || got.CIRerunChecks != "" {
		t.Fatalf("%+v %v", got, err)
	}
}
