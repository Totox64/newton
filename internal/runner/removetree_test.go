package runner_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"newton/internal/runner"
)

func TestRemoveTree(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "dehors")
	dir := filepath.Join(root, "t")
	readOnly := filepath.Join(dir, "mod", "cache")
	for _, d := range []string{outside, readOnly} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(outside, "f"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(readOnly, "f"), []byte("x"), 0o400)
	if err := os.Symlink(outside, filepath.Join(dir, "lien")); err != nil {
		t.Fatal(err)
	}
	os.Chmod(readOnly, 0o500)
	os.Chmod(filepath.Dir(readOnly), 0o500)

	if err := runner.RemoveTree(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("toujours là :", err)
	}
	// A link given as the directory is removed alone.
	link := filepath.Join(root, "lien")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := runner.RemoveTree(link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("lien toujours là :", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "f")); err != nil {
		t.Fatal("cible touchée :", err)
	}
	if err := runner.RemoveTree(filepath.Join(root, "absent")); err != nil {
		t.Fatal(err)
	}
}
