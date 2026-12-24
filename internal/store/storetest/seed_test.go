package storetest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A process that only reopens existing databases, such as a subprocess of a test, must not run the migrations.
func TestSeedBuildsNoTemplateForAnExistingFile(t *testing.T) {
	// Not parallel: it replaces the template variable.
	saved := template
	t.Cleanup(func() { template = saved })
	built := 0
	template = func() ([]byte, error) {
		built++
		return nil, errors.New("modèle construit")
	}
	path := filepath.Join(t.TempDir(), "newton.db")
	if err := os.WriteFile(path, []byte("déjà là"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Seed(path); err != nil || built != 0 {
		t.Fatal(built, err)
	}
}
