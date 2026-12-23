// Package storetest gives tests a database that is already migrated, so that migrations run once per test
// binary instead of once per test. Only tests import it.
package storetest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"newton/internal/store"
)

// template returns the bytes of a freshly migrated database. It is built from the migrations of the code:
// adding one needs no change here.
var template = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "newton-modele-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "newton.db")
	s, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	// Closing moves the WAL back into the file: the file alone is then the whole database.
	if err := s.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

// Seed writes a migrated database at path. An existing file is left untouched.
func Seed(path string) error {
	// Checked before building the template: reopening a database must not run the migrations.
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := template()
	if err != nil {
		return fmt.Errorf("base modèle : %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// Open is store.Open for tests: a missing database is copied from the template instead of being migrated.
func Open(path string) (*store.Store, error) {
	if err := Seed(path); err != nil {
		return nil, err
	}
	return store.Open(path)
}
