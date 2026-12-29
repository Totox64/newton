package gocache_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"newton/internal/gocache"
)

const idle = 25 * time.Hour

func expire(t *testing.T, c *gocache.Cache) time.Time {
	t.Helper()
	next, err := c.Expire(context.Background(), idle)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func TestExpireEmptiesAnUnusedCache(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "go-cache")
	files := []string{"README", "trim.txt", "testexpire.txt", "00/a-a", "01/exe-d/tool", "fuzz/pkg/f"}
	for _, name := range files {
		put(t, dir, name, 27*time.Hour)
	}
	backdate(t, filepath.Join(dir, "01/exe-d"), 26*time.Hour)
	// Far under its limit: an unused cache goes all the same.
	if next := expire(t, gocache.New(dir, 1<<40, protect)); !next.IsZero() {
		t.Fatal(next)
	}
	wantFiles(t, dir, false, "README", "trim.txt", "testexpire.txt", "00", "01", "fuzz")
	wantFiles(t, dir, true, "")
}

func TestExpireKeepsACacheUsedRecently(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	put(t, dir, "00/old-a", 100*time.Hour)
	put(t, dir, "01/last-a", 24*time.Hour+30*time.Minute)
	put(t, dir, "trim.txt", time.Minute) // written by Go on its own: not a use
	fi, err := os.Stat(filepath.Join(dir, "01/last-a"))
	if err != nil {
		t.Fatal(err)
	}
	if next := expire(t, gocache.New(dir, 0, protect)); !next.Equal(fi.ModTime().Add(idle)) {
		t.Fatal(next, fi.ModTime())
	}
	wantFiles(t, dir, true, "00/old-a", "01/last-a", "trim.txt")
}

func TestExpireOfAMissingOrEmptyCache(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "go-cache")
	c := gocache.New(dir, 0, protect)
	if next := expire(t, c); !next.IsZero() {
		t.Fatal(next)
	}
	wantFiles(t, dir, false, "")
	put(t, dir, "README", 100*time.Hour)
	if next := expire(t, c); !next.IsZero() {
		t.Fatal(next)
	}
}

func TestExpireWaitsForTheAgents(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := gocache.New(dir, 0, protect)
	leave, err := c.Enter()
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "00/a-a", 100*time.Hour)
	if next := expire(t, c); !next.IsZero() {
		t.Fatal(next)
	}
	wantFiles(t, dir, true, "00/a-a")
	leave()
	expire(t, c)
	wantFiles(t, dir, false, "00/a-a")
}

// An agent which enters during the removal stops it, even if it has left before the next one.
func TestExpireStopsWhenAnAgentComes(t *testing.T) {
	t.Parallel()
	for name, stays := range map[string]bool{"reste": true, "repart": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			put(t, dir, "00/a-a", 100*time.Hour)
			put(t, dir, "01/b-a", 100*time.Hour)
			c := gocache.New(dir, 0, protect)
			removals := 0
			c.OnRemove(func() {
				if removals++; removals == 1 {
					leave, err := c.Enter()
					if err != nil {
						t.Error(err)
					} else if !stays {
						leave()
					}
				}
			})
			expire(t, c)
			wantFiles(t, dir, false, "00")
			wantFiles(t, dir, true, "01/b-a")
		})
	}
}

func TestExpireRefusesALinkAndStaysInside(t *testing.T) {
	t.Parallel()
	outside, dir := t.TempDir(), t.TempDir()
	put(t, outside, "keep", 100*time.Hour)
	put(t, dir, "00/a-a", 100*time.Hour)
	if err := os.Symlink(outside, filepath.Join(dir, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "go-cache")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := gocache.New(link, 0, protect).Expire(context.Background(), idle); err == nil {
		t.Fatal("lien accepté")
	}
	wantFiles(t, outside, true, "keep")
	// A negative delay: the link, dated now, would otherwise count as a use.
	if _, err := gocache.New(dir, 0, protect).Expire(context.Background(), -time.Hour); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, dir, false, "00/a-a")
	wantFiles(t, outside, true, "keep")
}

func TestExpireReportsFailuresAndStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	put(t, dir, "00/stuck-a", 100*time.Hour)
	c := gocache.New(dir, 0, protect)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Expire(ctx, idle); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	wantFiles(t, dir, true, "00/stuck-a")
	skipIfRightsAreIgnored(t)
	put(t, dir, "01/free-a", 100*time.Hour)
	locked := filepath.Join(dir, "00")
	os.Chmod(locked, 0o500)
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	if _, err := c.Expire(context.Background(), idle); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	wantFiles(t, dir, false, "01")
}

// With the real go command: an agent which starts during the removal of the whole cache builds without failing.
func TestExpireDoesNotBreakABuild(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("test long : compile avec le vrai go")
	}
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go introuvable :", err)
	}
	module, dir := t.TempDir(), filepath.Join(t.TempDir(), "go-cache")
	for name, content := range map[string]string{
		"go.mod":   "module essai\n\ngo 1.24\n",
		"main.go":  "package main\n\nimport \"essai/lib\"\n\nfunc main() { println(lib.Name) }\n",
		"lib/a.go": "package lib\n\nconst Name = \"essai\"\n",
	} {
		os.MkdirAll(filepath.Dir(filepath.Join(module, name)), 0o700)
		if err := os.WriteFile(filepath.Join(module, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := gocache.New(dir, 0, protect)
	build := func() {
		leave, err := c.Enter()
		if err != nil {
			t.Fatal(err)
		}
		defer leave()
		cmd := exec.Command(gobin, "build", "-o", filepath.Join(t.TempDir(), "essai"), ".")
		cmd.Dir = module
		cmd.Env = append(os.Environ(), "GOCACHE="+dir, "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compilation : %v\n%s", err, out)
		}
	}
	build()
	for range 5 {
		filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
			if err == nil {
				backdate(t, path, 100*time.Hour)
			}
			return nil
		})
		done := make(chan error)
		go func() {
			_, err := c.Expire(context.Background(), idle)
			done <- err
		}()
		build()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
