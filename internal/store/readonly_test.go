package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenReadOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "newton.db")
	originBase(t, path) // version 18, en WAL
	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.db.Exec(`DELETE FROM command_measures`); err == nil {
		t.Error("écriture acceptée")
	}
	if err := ro.SetMachineShare(20, 20); err == nil {
		t.Error("écriture acceptée")
	}
	dst := filepath.Join(dir, "copie.db")
	if err := ro.CopyTo(dst); err != nil {
		t.Fatal(err)
	}
	version := func(p string) (v, n int) {
		db, err := sql.Open("sqlite", "file:"+p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.QueryRow(`SELECT (SELECT * FROM pragma_user_version), (SELECT COUNT(*) FROM command_measures)`).Scan(&v, &n); err != nil {
			t.Fatal(err)
		}
		return v, n
	}
	for _, p := range []string{path, dst} {
		if v, n := version(p); v != 18 || n != 1 {
			t.Errorf("%s : version %d, %d mesures", p, v, n)
		}
	}

	missing := filepath.Join(dir, "absente.db")
	if s, err := OpenReadOnly(missing); err == nil {
		s.Close()
		t.Error("base absente ouverte")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Error("base absente créée")
	}
}
