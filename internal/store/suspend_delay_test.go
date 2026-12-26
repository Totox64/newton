package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

var suspensionEvents = []string{"suspension_debut", "suspension_fin"}

// A version 36 database keeps its events and accepts the suspension kinds; the list of kinds stays closed.
func TestMigration037AddsSuspendDelay(t *testing.T) {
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
	for _, q := range []string{
		`PRAGMA user_version = 36`,
		`INSERT INTO events (at, kind, message) VALUES ('2026-12-01T00:00:00Z', 'relance_ci', 'ancien')`,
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
	for _, kind := range suspensionEvents {
		if err := s.AddEvent(Event{Kind: kind, Message: "nouveau"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddEvent(Event{Kind: "inconnu", Message: "x"}); err == nil {
		t.Error("type inconnu accepté")
	}
	evs, err := s.Events()
	if err != nil || len(evs) != 3 || evs[0].Message != "ancien" {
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
	if got := []string{EventSuspensionDebut, EventSuspensionFin}; !slices.Equal(got, suspensionEvents) {
		t.Fatal(got)
	}
}

func TestSuspendDelaySetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	s, err := OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	if n, err := s.SuspendDelay(); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	for _, want := range []int{0, 24} {
		if err := s.SetSuspendDelay(want); err != nil {
			t.Fatal(err)
		}
		s.Close()
		if s, err = Open(path); err != nil {
			t.Fatal(err)
		}
		if n, err := s.SuspendDelay(); err != nil || n != want {
			t.Fatal(want, n, err)
		}
	}
	for _, bad := range []int{-1, 25} {
		if s.SetSuspendDelay(bad) == nil {
			t.Error(bad, "accepté")
		}
	}
}

// Only a successful update marked as automatic counts.
func TestLastAutoUpdate(t *testing.T) {
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	record := func(attempt string, ok bool, after time.Duration, auto bool) {
		t.Helper()
		if auto {
			if err := s.MarkAutoAttempt(attempt); err != nil {
				t.Fatal(err)
			}
		}
		u := Update{Attempt: attempt, Commit: attempt, From: "aaa", OK: ok, At: at.Add(after)}
		if !ok {
			u.Stage = StageConstruction
		}
		if err := s.RecordUpdate(u); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want time.Time) {
		t.Helper()
		got, ok, err := s.LastAutoUpdate()
		if err != nil || ok != !want.IsZero() || !got.Equal(want) {
			t.Fatal(got, ok, err, "attendu", want)
		}
	}
	check(time.Time{})
	record("a", false, 0, true)
	record("b", true, time.Minute, false)
	check(time.Time{})
	record("c", true, 2*time.Minute, true)
	record("d", true, 3*time.Minute, false)
	record("e", false, 4*time.Minute, true)
	check(at.Add(2 * time.Minute))
}

func TestSuspensionOpen(t *testing.T) {
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	check := func(want bool) {
		t.Helper()
		if got, err := s.SuspensionOpen(); err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	add := func(kind string) {
		t.Helper()
		// Same second on purpose: the order of insertion decides.
		if err := s.AddEvent(Event{At: at, Kind: kind, Message: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	check(false)
	add(EventSuspensionDebut)
	add(EventRelance)
	check(true)
	add(EventSuspensionFin)
	check(false)
}
