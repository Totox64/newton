package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestMigration043AddsTicketClosures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:42] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 42`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, archived, created_at) VALUES (1,'bug','t','d',1,'x')`)
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.EndedTickets()
	if err != nil || !slices.Equal(got, []EndedTicket{{ID: 1, Project: "p"}}) {
		t.Fatal(got, err)
	}
}

// closureBench holds one ticket of each kind: open ones, and closed ones without a date of merge.
func closureBench(t *testing.T) *Store {
	t.Helper()
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.CreateProject("boutique", "u", "main"); err != nil {
		t.Fatal(err)
	}
	return s
}

func closureTicket(t *testing.T, s *Store, change func(*Ticket)) int64 {
	t.Helper()
	tk, err := s.CreateTicket(1, "feature", "T", "d")
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		if _, err := s.UpdateTicket(tk.ID, change); err != nil {
			t.Fatal(err)
		}
	}
	return tk.ID
}

func TestEndedTicketsAndDateClosures(t *testing.T) {
	s := closureBench(t)
	// Open tickets, in every state where their files must be kept.
	for _, state := range []string{"idle", "running", "question", "quota", "error", "validation"} {
		closureTicket(t, s, func(x *Ticket) { x.Step, x.State = "developpement", state })
	}
	closureTicket(t, s, func(x *Ticket) { x.Paused = true })
	merged := closureTicket(t, s, func(x *Ticket) { x.Step, x.MergedAt = "termine", 500 })
	done := closureTicket(t, s, func(x *Ticket) { x.Step = "termine" })
	cancelled := closureTicket(t, s, func(x *Ticket) { x.Archived = true })
	proposal, err := s.CreateProposal(1, "feature", "P", "d", Origin{Audit: "1", Pass: "Code"})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.RejectProposal(proposal.ID, "non"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	want := func(dates ...int64) []EndedTicket {
		var out []EndedTicket
		for i, id := range []int64{merged, done, cancelled, proposal.ID} {
			out = append(out, EndedTicket{ID: id, Project: "boutique", ClosedAt: dates[i]})
		}
		return out
	}
	check := func(expected []EndedTicket) {
		t.Helper()
		got, err := s.EndedTickets()
		if err != nil || !slices.Equal(got, expected) {
			t.Fatal(got, err, "attendu", expected)
		}
	}
	check(want(500, 0, 0, 0))
	if err := s.DateClosures(time.Unix(1000, 0)); err != nil {
		t.Fatal(err)
	}
	check(want(500, 1000, 1000, 1000))
	later := closureTicket(t, s, func(x *Ticket) { x.Archived = true })
	if err := s.DateClosures(time.Unix(2000, 0)); err != nil {
		t.Fatal(err)
	}
	check(append(want(500, 1000, 1000, 1000), EndedTicket{ID: later, Project: "boutique", ClosedAt: 2000}))
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM ticket_closures`).Scan(&rows); err != nil || rows != 4 {
		t.Fatal(rows, err)
	}
}
