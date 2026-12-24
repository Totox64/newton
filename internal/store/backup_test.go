package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// Une base en version 16 passe en 17 sans perdre ses événements ni ses actions, et son schéma est celui d'une neuve.
func TestMigration017KeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:16] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 16`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO events (at, kind, message, project_id) VALUES ('2026-12-20T10:00:00Z','echec','m',1)`,
		`INSERT INTO usage_actions (at, screen, action, result, project_id, clicks) VALUES ('2026-12-20T10:00:00Z','reglages','lancer_audit','acceptee',1,2)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s := openStore(t, path)
	evs, err := s.Events()
	if err != nil || len(evs) != 1 || evs[0].Message != "m" {
		t.Fatal(evs, err)
	}
	rows, err := s.UsageRows()
	if err != nil || len(rows) != 1 || rows[0].Action != ActLancerAudit || rows[0].Clicks != 2 {
		t.Fatal(rows, err)
	}
	for _, k := range []string{EventMajDebut, EventMajReussie, EventMajEchec, EventRetourArriere} {
		if err := s.AddEvent(Event{Kind: k, Message: "m"}); err != nil {
			t.Fatal(k, err)
		}
	}
	for _, a := range []string{ActReglerMajAuto, ActLancerMaj} {
		if err := s.AddUsage(Usage{Screen: ScreenReglages, Action: a, Result: UsageAcceptee}); err != nil {
			t.Fatal(a, err)
		}
	}
	if on, err := s.AutoUpdate(); err != nil || on {
		t.Fatal("l'interrupteur doit être coupé par défaut", on, err)
	}
	fresh := openFresh(t, filepath.Join(t.TempDir(), "neuve.db"))
	a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db)
	if len(a) != len(b) {
		t.Fatalf("schémas différents :\n%v\n%v", a, b)
	}
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("schémas différents :\n%v\n%v", a[i], b[i])
		}
	}
}

func userVersion(t *testing.T, path string) (v int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// Sauvegarde, puis modification et migration, puis restauration : tout est retrouvé, au schéma d'origine.
func TestBackupAndRestore(t *testing.T) {
	dir := t.TempDir()
	path, saved := filepath.Join(dir, "newton.db"), filepath.Join(dir, "sauvegarde.db")
	s, err := OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.CreateProject("p", "u", "main")
	sub, _ := s.CreateSubscription("perso", "tok-secret")
	tk, _ := s.CreateTicket(p.ID, "bug", "Avant", "d")
	if _, err := s.db.Exec(`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at) VALUES (?,?,?,'analyste','m','done','x')`, tk.ID, p.ID, sub.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO questions (ticket_id, run_id, text, answer, asked_at) VALUES (?,1,'Q ?','oui','x')`, tk.ID); err != nil {
		t.Fatal(err)
	}
	s.Close()

	counts, err := Backup(path, saved)
	if err != nil || counts.Projects != 1 || counts.Tickets != 1 {
		t.Fatal(counts, err)
	}
	if fi, err := os.Stat(saved); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode(), err)
	}
	version := userVersion(t, saved)

	// La nouvelle version migre puis abîme les données.
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM questions`, `UPDATE subscriptions SET token = ''`, `UPDATE tickets SET title = 'Après'`, `PRAGMA user_version = 99`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// Un WAL resté sur le disque (arrêt brutal) ne doit pas être rejoué sur la base restaurée.
	wal, _ := os.ReadFile(path + "-wal")
	db.Close()
	if len(wal) == 0 {
		t.Fatal("pas de WAL à laisser")
	}
	os.WriteFile(path+"-wal", wal, 0o600)

	if err := Restore(saved, path); err != nil {
		t.Fatal(err)
	}
	if v := userVersion(t, path); v != version {
		t.Fatal("user_version", v, version)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode(), err)
	}
	s = openStore(t, path)
	got, err := s.Ticket(tk.ID)
	tokens, _ := s.SubscriptionTokens()
	var answer string
	s.db.QueryRow(`SELECT answer FROM questions`).Scan(&answer)
	if err != nil || got.Title != "Avant" || answer != "oui" || len(tokens) != 1 || tokens[0] != "tok-secret" {
		t.Fatal(got.Title, answer, tokens, err)
	}
}

func TestHealth(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "newton.db"))
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateTicket(p.ID, "bug", "T", "d")
	h, err := s.Health()
	if err != nil || h.Schema != len(migrations) || h.Expected != len(migrations) || !h.Sound || h.Projects != 1 || h.Tickets != 1 {
		t.Fatalf("%+v %v", h, err)
	}
}
