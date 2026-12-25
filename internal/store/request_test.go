package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

// edit is the request of tk with another title, so that a write is visible.
func edit(tk Ticket) Request {
	return Request{Kind: "bug", Title: "new", Description: "new text", Parent: tk.Parent}
}

func setTicket(t *testing.T, s *Store, id int64, fn func(*Ticket)) {
	t.Helper()
	if _, err := s.UpdateTicket(id, fn); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, s *Store, id int64) Ticket {
	t.Helper()
	tk, err := s.Ticket(id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestEditableStates(t *testing.T) {
	for _, c := range []struct {
		name string
		tk   Ticket
		want bool
	}{
		{"backlog", Ticket{Step: "backlog", State: "idle"}, true},
		{"paused", Ticket{Step: "backlog", State: "idle", Paused: true}, true},
		{"waits parent", Ticket{Step: "backlog", State: "idle", WaitsParent: true}, true},
		{"failed start", Ticket{Step: "backlog", State: "failed"}, true},
		{"starting", Ticket{Step: "backlog", State: "running"}, false},
		{"cancelled", Ticket{Step: "backlog", State: "idle", Archived: true}, false},
		{"proposal", Ticket{Step: StepPropositions, State: "idle"}, false},
		{"specification", Ticket{Step: "specification", State: "idle"}, false},
		{"done", Ticket{Step: "termine", State: "idle"}, false},
	} {
		if got := c.tk.Editable(); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestEditRequestWritesTheRequestOnly(t *testing.T) {
	s, _ := parentStore(t)
	a, tk := child(t, s, 0), child(t, s, 0)
	on := true
	setTicket(t, s, tk.ID, func(x *Ticket) { x.Paused, x.Prio, x.Autonomous = true, true, &on })
	before := get(t, s, tk.ID)
	r := edit(before)
	r.Parent = a.ID
	swapped := 0
	if err := s.EditRequest(tk.ID, r, func() error { swapped++; return nil }); err != nil {
		t.Fatal(err)
	}
	got := get(t, s, tk.ID)
	if got.Kind != "bug" || got.Title != "new" || got.Description != "new text" || got.Parent != a.ID || !got.WaitsParent || swapped != 1 {
		t.Fatalf("%+v swapped %d", got, swapped)
	}
	if got.Position != before.Position || !got.Paused || !got.Prio || got.Autonomous == nil || !*got.Autonomous {
		t.Fatalf("%+v", got)
	}
	r.Parent = 0
	if err := s.EditRequest(tk.ID, r, nil); err != nil {
		t.Fatal(err)
	}
	if got := get(t, s, tk.ID); got.Parent != 0 || got.WaitsParent {
		t.Fatalf("%+v", got)
	}
}

func TestEditRequestRefusesATicketThatLeft(t *testing.T) {
	s, _ := parentStore(t)
	for name, fn := range map[string]func(*Ticket){
		"starting":      func(x *Ticket) { x.State = "running" },
		"specification": func(x *Ticket) { x.Step = "specification" },
		"proposal":      func(x *Ticket) { x.Step = StepPropositions },
		"cancelled":     func(x *Ticket) { x.Archived = true },
	} {
		tk := child(t, s, 0)
		setTicket(t, s, tk.ID, fn)
		err := s.EditRequest(tk.ID, edit(tk), func() error { t.Error(name, "swap called"); return nil })
		if got := get(t, s, tk.ID); !errors.Is(err, ErrNotEditable) || got.Title != "t" {
			t.Errorf("%s: %v %+v", name, err, got)
		}
	}
}

func TestEditRequestRefusesABadParent(t *testing.T) {
	s, _ := parentStore(t)
	tk := child(t, s, 0)
	direct := child(t, s, tk.ID)
	chained := child(t, s, direct.ID)
	done, cancelled, proposal := child(t, s, 0), child(t, s, 0), child(t, s, 0)
	setTicket(t, s, done.ID, func(x *Ticket) { x.Step = "termine" })
	setTicket(t, s, cancelled.ID, func(x *Ticket) { x.Archived = true })
	setTicket(t, s, proposal.ID, func(x *Ticket) { x.Step = StepPropositions })
	other, err := s.CreateTicket(2, "feature", "t", "d")
	if err != nil {
		t.Fatal(err)
	}
	for _, parent := range []int64{tk.ID, direct.ID, chained.ID, done.ID, cancelled.ID, proposal.ID, other.ID, 9999} {
		r := edit(tk)
		r.Parent = parent
		err := s.EditRequest(tk.ID, r, func() error { t.Error(parent, "swap called"); return nil })
		if got := get(t, s, tk.ID); !errors.Is(err, ErrBadParent) || got.Title != "t" || got.Parent != 0 {
			t.Errorf("%d: %v %+v", parent, err, got)
		}
	}
}

func TestParentCandidates(t *testing.T) {
	s, _ := parentStore(t)
	a := child(t, s, 0)
	tk := child(t, s, a.ID)
	direct := child(t, s, tk.ID)
	child(t, s, direct.ID)
	gone := child(t, s, tk.ID)
	free := child(t, s, gone.ID) // its chain to tk is broken by a cancelled ticket
	setTicket(t, s, gone.ID, func(x *Ticket) { x.Archived = true })
	tickets, err := s.TicketsByProject(1)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, c := range ParentCandidates(get(t, s, tk.ID), tickets) {
		ids = append(ids, c.ID)
	}
	if !slices.Equal(ids, []int64{a.ID, free.ID}) {
		t.Fatal(ids)
	}
}

func TestEditRequestKeepsItsCurrentParent(t *testing.T) {
	s, _ := parentStore(t)
	for _, fn := range []func(*Ticket){
		func(x *Ticket) { x.Step = "termine" },
		func(x *Ticket) { x.Archived = true },
	} {
		a := child(t, s, 0)
		tk := child(t, s, a.ID)
		setTicket(t, s, a.ID, fn)
		if err := s.EditRequest(tk.ID, edit(get(t, s, tk.ID)), nil); err != nil {
			t.Fatal(err)
		}
		if got := get(t, s, tk.ID); got.Parent != a.ID || got.Title != "new" {
			t.Fatalf("%+v", got)
		}
	}
}

func TestEditRequestSwapFailureChangesNothing(t *testing.T) {
	s, _ := parentStore(t)
	a, tk := child(t, s, 0), child(t, s, 0)
	r := edit(tk)
	r.Parent = a.ID
	boom := errors.New("boom")
	err := s.EditRequest(tk.ID, r, func() error { return boom })
	if got := get(t, s, tk.ID); !errors.Is(err, boom) || got.Title != "t" || got.Kind != "feature" || got.Parent != 0 {
		t.Fatalf("%v %+v", err, got)
	}
}

// The scheduler reads the tickets before claiming them: a parent given in between must still hold the ticket.
func TestClaimRefusesABacklogTicketWaitingForItsParent(t *testing.T) {
	s, _ := parentStore(t)
	a, tk := child(t, s, 0), child(t, s, 0)
	r := edit(tk)
	r.Parent = a.ID
	if err := s.EditRequest(tk.ID, r, nil); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Claim(tk.ID, "idle"); ok || err != nil {
		t.Fatal(ok, err)
	}
	setTicket(t, s, a.ID, func(x *Ticket) { x.Step = "termine" })
	if ok, err := s.Claim(tk.ID, "idle"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := s.EditRequest(tk.ID, edit(tk), nil); !errors.Is(err, ErrNotEditable) {
		t.Fatal(err)
	}
}

func TestMigrationEditRequestKeepsUsageRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:36] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	const insert = `INSERT INTO usage_actions (at, screen, action, result) VALUES ('x', 'fiche', ?, 'acceptee')`
	db.Exec(`PRAGMA user_version = 36`)
	if _, err := db.Exec(insert, "passer_premier"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var kept int
	s.db.QueryRow(`SELECT COUNT(*) FROM usage_actions WHERE action = 'passer_premier'`).Scan(&kept)
	if _, err := s.db.Exec(insert, ActModifierDemande); err != nil || kept != 1 {
		t.Fatal(err, kept)
	}
	if _, err := s.db.Exec(insert, "inconnue"); err == nil {
		t.Fatal("unknown action accepted")
	}
}
