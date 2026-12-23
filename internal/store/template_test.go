package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// The tests of this package cannot import storetest (import cycle): this is the same mechanism. Migration tests
// keep calling Open, which really runs the migrations.
var testTemplate = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "newton-modele-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "newton.db")
	s, err := Open(path)
	if err != nil {
		return nil, err
	}
	if err := s.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

// OpenSeededForTest is Open with a missing database copied from the template. It is exported for the
// store_test tests, so that there is one template per test binary.
func OpenSeededForTest(path string) (*Store, error) {
	if _, err := os.Stat(path); err == nil {
		return Open(path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	data, err := testTemplate()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return Open(path)
	}
	if err != nil {
		return nil, err
	}
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	return Open(path)
}
