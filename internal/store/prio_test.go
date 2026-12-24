package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// A version 29 database keeps its tickets, none of them PRIO, and its usage actions.
func TestMigration030AddsPrio(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:29] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	insert := `INSERT INTO usage_actions (at, screen, action, result) VALUES ('2026-12-20T10:00:00Z', 'fiche', ?, 'acceptee')`
	for _, q := range []string{
		`PRAGMA user_version = 29`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(insert, "passer_premier"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if tk, err := s.Ticket(1); err != nil || tk.Title != "t" || tk.Prio {
		t.Fatalf("%+v %v", tk, err)
	}
	var kept int
	s.db.QueryRow(`SELECT COUNT(*) FROM usage_actions WHERE action = 'passer_premier'`).Scan(&kept)
	if kept != 1 {
		t.Fatal("kept rows:", kept)
	}
	for _, action := range []string{ActReglerPrioTicket, ActReprendreLancements} {
		if _, err := s.db.Exec(insert, action); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(insert, "inconnue"); err == nil {
		t.Fatal("unknown action accepted")
	}
	fresh, err := Open(filepath.Join(t.TempDir(), "neuve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schemas differ:\n%v\n%v", a, b)
	}
}

func TestPrioIsStored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	s, err := OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.CreateProject("p", "u", "main")
	plain, err := s.CreateTicket(p.ID, "feature", "plain", "d")
	if err != nil || plain.Prio {
		t.Fatalf("%+v %v", plain, err)
	}
	urgent, err := s.CreatePrioTicket(p.ID, 0, "bug", "urgent", "d", nil)
	if err != nil || !urgent.Prio || urgent.Position != plain.Position+1 {
		t.Fatalf("%+v %v", urgent, err)
	}
	child, err := s.CreatePrioTicket(p.ID, plain.ID, "bug", "child", "d", nil)
	if err != nil || !child.Prio || child.Parent != plain.ID {
		t.Fatalf("%+v %v", child, err)
	}
	if _, err := s.UpdateTicket(plain.ID, func(x *Ticket) { x.Prio = true }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTicket(urgent.ID, func(x *Ticket) { x.Prio = false }); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for id, want := range map[int64]bool{plain.ID: true, urgent.ID: false, child.ID: true} {
		if tk, err := s.Ticket(id); err != nil || tk.Prio != want {
			t.Errorf("ticket %d: prio %v %v, want %v", id, tk.Prio, err, want)
		}
	}
}
