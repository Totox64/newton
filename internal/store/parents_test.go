package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// parentStore opens a fresh database with two projects.
func parentStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "newton.db")
	s, err := OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	for _, name := range []string{"p", "q"} {
		if _, err := s.CreateProject(name, "u", "main"); err != nil {
			t.Fatal(err)
		}
	}
	return s, path
}

func child(t *testing.T, s *Store, parent int64) Ticket {
	t.Helper()
	tk, err := s.CreateChildTicket(1, parent, "feature", "t", "d")
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestMigrationTicketParentKeepsTickets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:23] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 23`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'feature','old','d','x')`)
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, err := s.Ticket(1)
	if err != nil || tk.Title != "old" || tk.Parent != 0 {
		t.Fatalf("%+v %v", tk, err)
	}
}

func TestCreateChildTicketKeepsTheLink(t *testing.T) {
	s, path := parentStore(t)
	a := child(t, s, 0)
	b, c := child(t, s, a.ID), child(t, s, a.ID)
	d := child(t, s, b.ID) // chain a -> b -> d
	if a.Parent != 0 || b.Parent != a.ID || c.Parent != a.ID || d.Parent != b.ID {
		t.Fatal(a.Parent, b.Parent, c.Parent, d.Parent)
	}
	s.Close()
	s2, err := OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got, _ := s2.Ticket(d.ID); got.Parent != b.ID {
		t.Fatalf("%+v", got)
	}
}

func TestCreateChildTicketRefusesBadParent(t *testing.T) {
	s, _ := parentStore(t)
	other, _ := s.CreateTicket(2, "feature", "other", "")
	done := child(t, s, 0)
	s.UpdateTicket(done.ID, func(x *Ticket) { x.Step = "termine" })
	cancelled := child(t, s, 0)
	s.UpdateTicket(cancelled.ID, func(x *Ticket) { x.Archived = true })
	proposal := child(t, s, 0)
	s.UpdateTicket(proposal.ID, func(x *Ticket) { x.Step = StepPropositions })

	count := func() (n int) {
		s.db.QueryRow(`SELECT COUNT(*) FROM tickets`).Scan(&n)
		return n
	}
	before := count()
	for name, id := range map[string]int64{"missing": 999, "negative": -1, "other project": other.ID, "done": done.ID,
		"cancelled": cancelled.ID, "proposal": proposal.ID} {
		if _, err := s.CreateChildTicket(1, id, "feature", "t", "d"); !errors.Is(err, ErrBadParent) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if count() != before {
		t.Fatal("a refused ticket was created")
	}
}

func TestWaitsParent(t *testing.T) {
	s, _ := parentStore(t)
	a := child(t, s, 0)
	b := child(t, s, a.ID)
	set := func(id int64, fn func(*Ticket)) {
		t.Helper()
		if _, err := s.UpdateTicket(id, fn); err != nil {
			t.Fatal(err)
		}
	}
	waits := func(id int64) bool {
		t.Helper()
		tk, err := s.Ticket(id)
		if err != nil {
			t.Fatal(err)
		}
		return tk.WaitsParent
	}
	if waits(a.ID) {
		t.Fatal("a ticket without parent waits")
	}
	if !b.WaitsParent {
		t.Fatal("the created child does not wait")
	}
	for name, fn := range map[string]func(*Ticket){
		"backlog":     func(x *Ticket) { x.Step, x.State, x.Paused = "backlog", "idle", false },
		"paused":      func(x *Ticket) { x.Paused = true },
		"failed":      func(x *Ticket) { x.Step, x.State = "developpement", "failed" },
		"question":    func(x *Ticket) { x.Step, x.State = "specification", "question" },
		"validation":  func(x *Ticket) { x.Step, x.State = "recette", "validation" },
		"integration": func(x *Ticket) { x.Step, x.State = "integration", "ci" },
	} {
		set(a.ID, fn)
		if !waits(b.ID) {
			t.Errorf("parent %s: the child does not wait", name)
		}
	}
	set(a.ID, func(x *Ticket) { x.Step = "termine" })
	if waits(b.ID) {
		t.Fatal("parent done: the child still waits")
	}
	set(a.ID, func(x *Ticket) { x.Step, x.Archived = "developpement", true })
	if waits(b.ID) {
		t.Fatal("parent cancelled: the child still waits")
	}
	set(a.ID, func(x *Ticket) { x.Archived = false })
	set(b.ID, func(x *Ticket) { x.Step = "specification" })
	if waits(b.ID) {
		t.Fatal("a started child does not wait anymore")
	}

	// Chain a -> b -> c with a done: c still waits for b.
	set(b.ID, func(x *Ticket) { x.Step = "backlog" })
	c := child(t, s, b.ID)
	set(a.ID, func(x *Ticket) { x.Step = "termine" })
	if waits(b.ID) || !waits(c.ID) {
		t.Fatal("chain: only c must wait")
	}
	// UpdateTicket can neither lose nor change the link.
	set(c.ID, func(x *Ticket) { x.Parent, x.WaitsParent, x.Paused = 0, false, true })
	if got, _ := s.Ticket(c.ID); got.Parent != b.ID || !got.WaitsParent {
		t.Fatalf("%+v", got)
	}
}
