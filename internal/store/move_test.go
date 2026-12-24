package store_test

import (
	"path/filepath"
	"slices"
	"testing"

	"newton/internal/store"
)

// columns returns the titles of a project's tickets, per step, in display order.
func columns(t *testing.T, s *store.Store, project int64) map[string]string {
	t.Helper()
	list, err := s.TicketsByProject(project)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, tk := range list {
		out[tk.Step] += tk.Title
	}
	return out
}

func TestMoveBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	s, err := store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	p, _ := s.CreateProject("p", "u", "main")
	q, _ := s.CreateProject("q", "v", "main")
	byTitle := map[string]store.Ticket{}
	add := func(project int64, title, step string) {
		tk, err := s.CreateTicket(project, "feature", title, "")
		if err != nil {
			t.Fatal(err)
		}
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = step })
		byTitle[title] = tk
	}
	// The columns are interleaved in the positions.
	add(p.ID, "A", "backlog")
	add(p.ID, "x", "specification")
	add(p.ID, "B", "backlog")
	add(p.ID, "y", "specification")
	add(p.ID, "C", "backlog")
	add(p.ID, "z", "specification")
	add(p.ID, "T", "termine")
	add(p.ID, "U", "termine")
	add(q.ID, "M", "backlog")
	add(q.ID, "N", "backlog")
	id := func(title string) int64 { return byTitle[title].ID }

	move := func(title, before, want string) {
		t.Helper()
		ok, err := s.MoveBefore(id(title), id(before), "backlog")
		if err != nil || !ok {
			t.Fatalf("%s before %q: %v, %v", title, before, ok, err)
		}
		got := columns(t, s, p.ID)
		if got["backlog"] != want || got["specification"] != "xyz" || got["termine"] != "TU" {
			t.Fatalf("%s before %q: %v, want backlog %s", title, before, got, want)
		}
		if other := columns(t, s, q.ID); other["backlog"] != "MN" {
			t.Fatal("other project changed:", other)
		}
	}
	move("C", "A", "CAB")
	move("C", "B", "ACB")
	move("A", "", "CBA") // "" : bottom of the column
	move("A", "", "CBA")
	move("B", "B", "CBA")
	move("B", "A", "CBA")

	refused := func(what string, ticket, before int64, step string) {
		t.Helper()
		positions := func() (out []int64) {
			list, _ := s.ActiveTickets()
			for _, tk := range list {
				out = append(out, tk.Position)
			}
			return out
		}
		was := positions()
		ok, err := s.MoveBefore(ticket, before, step)
		if err != nil || ok {
			t.Fatalf("%s: %v, %v", what, ok, err)
		}
		if now := positions(); !slices.Equal(was, now) {
			t.Fatalf("%s: positions written: %v then %v", what, was, now)
		}
	}
	refused("ticket no longer at this step", id("x"), id("A"), "backlog")
	refused("done column", id("U"), id("T"), "termine")
	refused("target of another project", id("A"), id("M"), "backlog")
	refused("target of another step", id("A"), id("x"), "backlog")
	refused("unknown target", id("A"), 999, "backlog")
	refused("unknown ticket", 999, 0, "backlog")
	s.UpdateTicket(id("y"), func(x *store.Ticket) { x.Archived = true })
	refused("archived ticket", id("y"), 0, "specification")
	refused("archived target", id("x"), id("y"), "specification")

	s.Close()
	if s, err = store.OpenSeededForTest(path); err != nil {
		t.Fatal(err)
	}
	if got := columns(t, s, p.ID)["backlog"]; got != "CBA" {
		t.Fatal("order lost after reopening:", got)
	}
	if err := s.MoveFirst(id("A")); err != nil {
		t.Fatal(err)
	}
	if got := columns(t, s, p.ID)["backlog"]; got != "ACB" {
		t.Fatal("MoveFirst:", got)
	}
	if _, err := s.CreateTicket(p.ID, "bug", "D", ""); err != nil {
		t.Fatal(err)
	}
	if got := columns(t, s, p.ID)["backlog"]; got != "ACBD" {
		t.Fatal("a new bug comes last:", got)
	}
}
