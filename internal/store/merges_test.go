package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
)

// Une base en version 20 reçoit la table des dates de fusion sans que ses tickets terminés changent.
func TestMigration021KeepsDoneTickets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:20] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 20`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at, step, pr_number, pr_url, ci_since)
			VALUES (1,'bug','t','d','x','termine',7,'https://github.com/a/b/pull/7',1797800000)`,
		`INSERT INTO sections (ticket_id, part, content, updated_at) VALUES (1,'spec','S','x')`,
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
	if err != nil || len(ts) != 1 {
		t.Fatal(ts, err)
	}
	got := ts[0]
	if got.Title != "t" || got.Description != "d" || got.Step != "termine" || got.PRNumber != 7 ||
		got.PRURL != "https://github.com/a/b/pull/7" || got.CISince != 1797800000 || got.MergedAt != 0 {
		t.Fatalf("%+v", got)
	}
	if sec, _ := s.Sections(1); sec["spec"] != "S" {
		t.Fatal(sec)
	}
	fresh, err := Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); !slices.Equal(a, b) {
		t.Fatalf("schémas différents :\n%v\n---\n%v", a, b)
	}
}

// La date de fusion s'écrit par UpdateTicket et se relit, sans être effacée par les écritures suivantes.
func TestMergedAtIsKept(t *testing.T) {
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, _ := s.CreateProject("p", "u", "main")
	tk, err := s.CreateTicket(p.ID, "bug", "t", "d")
	if err != nil {
		t.Fatal(err)
	}
	if tk.MergedAt != 0 {
		t.Fatal(tk.MergedAt)
	}
	check := func(when string) {
		t.Helper()
		one, err := s.Ticket(tk.ID)
		if err != nil || one.MergedAt != 1797800000 {
			t.Fatal(when, one.MergedAt, err)
		}
		all, err := s.TicketsByProject(p.ID)
		if err != nil || len(all) != 1 || all[0].MergedAt != 1797800000 {
			t.Fatal(when, all, err)
		}
	}
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.Step, x.MergedAt = "termine", 1797800000 }); err != nil {
		t.Fatal(err)
	}
	check("après écriture")
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.Branch = "" }); err != nil {
		t.Fatal(err)
	}
	check("après une autre écriture")
	if err := s.MoveFirst(tk.ID); err != nil {
		t.Fatal(err)
	}
	check("après « Passer en premier »")
}
