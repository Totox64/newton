package gocache_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"newton/internal/gocache"
)

func TestEnterCreatesPrivateDirectory(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "data", "go-cache")
	c := gocache.New(dir, 100, time.Hour)
	leave, err := c.Enter()
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	wantMode(t, dir, 0o700)
}

func TestEnterFixesWideRights(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "go-cache")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(dir, 0o777)
	leave, err := gocache.New(dir, 100, time.Hour).Enter()
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	wantMode(t, dir, 0o700)
}

func TestEnterRefusesALink(t *testing.T) {
	t.Parallel()
	target := t.TempDir()
	os.Chmod(target, 0o755)
	dir := filepath.Join(t.TempDir(), "go-cache")
	if err := os.Symlink(target, dir); err != nil {
		t.Fatal(err)
	}
	c := gocache.New(dir, 100, time.Hour)
	if _, err := c.Enter(); err == nil {
		t.Fatal("lien accepté")
	}
	wantMode(t, target, 0o755)
	if n := c.Active(); n != 0 {
		t.Fatal(n)
	}
}

func TestLeaveCountsOnce(t *testing.T) {
	t.Parallel()
	c := gocache.New(filepath.Join(t.TempDir(), "go-cache"), 100, time.Hour)
	first, err := c.Enter()
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.Enter()
	if err != nil {
		t.Fatal(err)
	}
	first()
	first()
	if n := c.Active(); n != 1 {
		t.Fatal(n)
	}
	second()
	second()
	if n := c.Active(); n != 0 {
		t.Fatal(n)
	}
}

func wantMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != mode {
		t.Fatalf("%s : droits %o, attendu %o", path, got, mode)
	}
}
