package storetest_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"newton/internal/store"
	"newton/internal/store/storetest"
)

// describe returns the schema and the version of the database at path.
func describe(t *testing.T, path string) (schema []string, version int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT type || ' ' || name || ' ' || coalesce(sql, '') FROM sqlite_master ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		schema = append(schema, line)
	}
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	return schema, version
}

func TestSeedMatchesOpen(t *testing.T) {
	t.Parallel()
	seeded, real := filepath.Join(t.TempDir(), "newton.db"), filepath.Join(t.TempDir(), "newton.db")
	if err := storetest.Seed(seeded); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(real)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	got, gotVersion := describe(t, seeded)
	want, wantVersion := describe(t, real)
	if gotVersion != wantVersion || gotVersion == 0 || !slices.Equal(got, want) {
		t.Fatalf("version %d, attendue %d\n%v\n%v", gotVersion, wantVersion, got, want)
	}
	if fi, err := os.Stat(seeded); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode(), err)
	}
}

func TestDatabasesShareNothing(t *testing.T) {
	t.Parallel()
	open := func() *store.Store {
		s, err := storetest.Open(filepath.Join(t.TempDir(), "newton.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	a, b := open(), open()
	if _, err := a.CreateProject("p", "u", "main"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*store.Store{b, open()} {
		if ps, err := s.Projects(); err != nil || len(ps) != 0 {
			t.Fatal(ps, err)
		}
	}
}

func TestSeedKeepsAnExistingFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "newton.db")
	if err := os.WriteFile(path, []byte("déjà là"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := storetest.Seed(path); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "déjà là" {
		t.Fatal(string(b), err)
	}
}
