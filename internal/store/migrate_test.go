package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// Part d'une base au schéma du plan 1/4 (version 0, tables déjà créées).
func TestMigrateFromV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, step, state, branch, created_at)
		VALUES (1,'feature','ancien','d','specification','done','newton/1-ancien','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','neuf','d','x')`)
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) || v < 2 {
		t.Fatal("version", v)
	}
	tk, _ := s.Ticket(1)
	// Les tickets de l'ancien modèle repartent du Backlog.
	if tk.Step != "backlog" || tk.State != "idle" || tk.Agent != "" || tk.Autonomous != nil || tk.Position != 1 {
		t.Fatalf("%+v", tk)
	}
	if tk2, _ := s.Ticket(2); tk2.Position != 2 || tk2.Step != "backlog" {
		t.Fatalf("%+v", tk2)
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal("seconde ouverture :", err)
	}
	s2.Close()
}

func TestFreshDatabaseIsAtLatestVersion(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatal("version", v)
	}
}

// Une base en version 2 passe en version 3 sans perdre ses tickets.
func TestMigration003(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:2] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 2`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, step, state, created_at)
		VALUES (1,'feature','t','d','recette','validation','x')`)
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v < 3 {
		t.Fatal("version", v)
	}
	tk, err := s.Ticket(1)
	if err != nil || tk.Title != "t" || tk.Step != "recette" || tk.State != "validation" || tk.PRNumber != 0 {
		t.Fatalf("%+v %v", tk, err)
	}
	if p, _ := s.Project(1); p.MergeMethod != "squash" || p.NoCI {
		t.Fatalf("%+v", p)
	}
}

// Une base en version 3 passe en version 4 : le compteur d'essais de nettoyage se lit et s'écrit.
func TestMigration004(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:3] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 3`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'feature','t','d','x')`)
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != 4 {
		t.Fatal("version", v)
	}
	if tk, _ := s.Ticket(1); tk.CleanupTries != 0 {
		t.Fatalf("%+v", tk)
	}
	s.UpdateTicket(1, func(x *Ticket) { x.CleanupTries = 3 })
	if tk, _ := s.Ticket(1); tk.CleanupTries != 3 {
		t.Fatalf("%+v", tk)
	}
}
