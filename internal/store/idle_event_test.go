package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
)

// A version 23 database keeps its events and accepts the idle wait kind; the list of kinds stays closed.
func TestMigration024AddsIdleWaitEvent(t *testing.T) {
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
	for _, q := range []string{
		`PRAGMA user_version = 23`,
		`INSERT INTO events (at, kind, message) VALUES ('2026-12-01T00:00:00Z', 'commande_forcee', 'ancien')`,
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
	if err := s.AddEvent(Event{Kind: EventAttenteInactive, Message: "nouveau"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddEvent(Event{Kind: "inconnu", Message: "x"}); err == nil {
		t.Error("type inconnu accepté")
	}
	evs, err := s.Events()
	if err != nil || len(evs) != 2 || evs[0].Message != "ancien" || evs[1].Kind != "attente_inactive" {
		t.Fatalf("%+v %v", evs, err)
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
