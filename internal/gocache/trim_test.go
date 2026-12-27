package gocache_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"newton/internal/gocache"
)

const (
	size    = 64 << 10 // size of each test file
	protect = 2 * time.Hour
)

// put writes a file of the test size, last used age ago.
func put(t *testing.T, dir, name string, age time.Duration) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	backdate(t, path, age)
}

func backdate(t *testing.T, path string, age time.Duration) {
	t.Helper()
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// usage is the size of dir as Trim counts it: the larger of the length and the disk space of each entry.
func usage(t *testing.T, dir string) (total int64) {
	t.Helper()
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		total += max(fi.Size(), fi.Sys().(*syscall.Stat_t).Blocks*512)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return total
}

func trim(t *testing.T, c *gocache.Cache) int64 {
	t.Helper()
	left, err := c.Trim(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return left
}

func wantFiles(t *testing.T, dir string, present bool, names ...string) {
	t.Helper()
	for _, name := range names {
		_, err := os.Lstat(filepath.Join(dir, name))
		if present && err != nil || !present && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s : présent attendu %v, erreur %v", name, present, err)
		}
	}
}

func TestTrimKeepsEverythingAtTheLimit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	put(t, dir, "00/a-a", 3*time.Hour)
	put(t, dir, "01/b-d", 4*time.Hour)
	total := usage(t, dir)
	if left := trim(t, gocache.New(dir, total, protect)); left != total {
		t.Fatal(left, total)
	}
	wantFiles(t, dir, true, "00/a-a", "01/b-d")
}

func TestTrimRemovesTheOldestFirst(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	put(t, dir, "00/recent-a", time.Hour)
	put(t, dir, "01/oldest-d", 5*time.Hour)
	put(t, dir, "02/middle-a", 3*time.Hour)
	put(t, dir, "fuzz/pkg/old", 4*time.Hour)
	limit := usage(t, dir) - size - 1
	if left := trim(t, gocache.New(dir, limit, protect)); left > limit || left != usage(t, dir) {
		t.Fatal(left, limit, usage(t, dir))
	}
	wantFiles(t, dir, false, "01/oldest-d", "fuzz/pkg/old")
	wantFiles(t, dir, true, "02/middle-a", "00/recent-a")
}

func TestTrimKeepsTheFilesOfGo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{"README", "trim.txt", "testexpire.txt", "00/a-a"} {
		put(t, dir, name, 5*time.Hour)
	}
	trim(t, gocache.New(dir, 0, protect))
	wantFiles(t, dir, true, "README", "trim.txt", "testexpire.txt")
	wantFiles(t, dir, false, "00/a-a")
}

// A cached executable is a directory, dated as a whole: emptying it would leave an invalid entry.
func TestTrimRemovesAnExecutableDirectoryAsAWhole(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	put(t, dir, "00/exe-d/tool", time.Minute)
	backdate(t, filepath.Join(dir, "00/exe-d"), 5*time.Hour)
	put(t, dir, "01/b-a", 3*time.Hour)
	limit := usage(t, dir) - 1
	trim(t, gocache.New(dir, limit, protect))
	wantFiles(t, dir, false, "00/exe-d")
	wantFiles(t, dir, true, "01/b-a")
}

func TestTrimNeverLeavesTheDirectory(t *testing.T) {
	t.Parallel()
	outside, dir := t.TempDir(), t.TempDir()
	put(t, outside, "keep", 10*time.Hour)
	put(t, outside, "sub/keep-d", 10*time.Hour)
	put(t, dir, "00/a-a", 5*time.Hour)
	for _, link := range []string{"00/link-d", "elsewhere"} {
		if err := os.Symlink(outside, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	trim(t, gocache.New(dir, 0, protect))
	wantFiles(t, outside, true, "keep", "sub/keep-d")
	wantFiles(t, dir, false, "00/a-a")

	// The reserved directory replaced by a link: refused.
	link := filepath.Join(t.TempDir(), "go-cache")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := gocache.New(link, 0, protect).Trim(context.Background()); err == nil {
		t.Fatal("lien accepté")
	}
	wantFiles(t, outside, true, "keep", "sub/keep-d")
}

func TestTrimKeepsRecentFilesWhileAnAgentRuns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := gocache.New(dir, 0, protect)
	leave, err := c.Enter()
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "00/recent-a", protect-time.Minute)
	put(t, dir, "01/old-a", protect+time.Minute)
	if left := trim(t, c); left <= size {
		t.Fatal("reste annoncé", left)
	}
	wantFiles(t, dir, true, "00/recent-a")
	wantFiles(t, dir, false, "01/old-a")
	leave()
	trim(t, c)
	wantFiles(t, dir, false, "00/recent-a")
}

func TestAgentEnteringDuringATrimIsProtected(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	put(t, dir, "00/oldest-a", time.Hour)
	put(t, dir, "01/next-a", 30*time.Minute)
	put(t, dir, "02/last-a", time.Minute)
	c := gocache.New(dir, 0, protect)
	removals := 0
	c.OnRemove(func() {
		if removals++; removals == 1 {
			// Called between two removals, lock released.
			if _, err := c.Enter(); err != nil {
				t.Error(err)
			}
		}
	})
	trim(t, c)
	wantFiles(t, dir, false, "00/oldest-a")
	wantFiles(t, dir, true, "01/next-a", "02/last-a")
}

func TestTrimReportsFailuresAndGoesOn(t *testing.T) {
	t.Parallel()
	skipIfRightsAreIgnored(t)
	dir := t.TempDir()
	put(t, dir, "00/stuck-a", 5*time.Hour)
	put(t, dir, "01/free-a", 4*time.Hour)
	locked := filepath.Join(dir, "00")
	os.Chmod(locked, 0o500)
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	c := gocache.New(dir, 0, protect)
	if _, err := c.Trim(context.Background()); !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	wantFiles(t, dir, true, "00/stuck-a")
	wantFiles(t, dir, false, "01/free-a")
	os.Chmod(locked, 0o700)
	trim(t, c)
	wantFiles(t, dir, false, "00/stuck-a")
}

// skipIfRightsAreIgnored skips when a file can be written in a read-only directory: root, or a user namespace that
// kept its capabilities.
func skipIfRightsAreIgnored(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	if os.WriteFile(filepath.Join(dir, "essai"), nil, 0o600) == nil {
		t.Skip("les droits des dossiers sont ignorés (root ou capacités conservées)")
	}
}

func TestTrimOfAMissingDirectory(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "go-cache")
	if left := trim(t, gocache.New(dir, 0, protect)); left != 0 {
		t.Fatal(left)
	}
	wantFiles(t, dir, false, "")
}

func TestTrimStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	put(t, dir, "00/a-a", 5*time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := gocache.New(dir, 0, protect).Trim(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	wantFiles(t, dir, true, "00/a-a")
}

// With the real go command: trimming while an agent builds never breaks its build.
func TestTrimDoesNotBreakARunningBuild(t *testing.T) {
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
	leave, err := c.Enter()
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	build := func() {
		cmd := exec.Command(gobin, "build", "-o", filepath.Join(t.TempDir(), "essai"), ".")
		cmd.Dir = module
		cmd.Env = append(os.Environ(), "GOCACHE="+dir, "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("compilation : %v\n%s", err, out)
		}
	}
	build()
	for range 5 {
		// Every file looks old before the build starts: only what the build uses is recent again.
		filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
			if err == nil {
				backdate(t, path, 5*time.Hour)
			}
			return nil
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error)
		go func() {
			var first error
			for ctx.Err() == nil && first == nil {
				if _, err := c.Trim(ctx); err != nil && !errors.Is(err, context.Canceled) {
					first = err
				}
			}
			done <- first
		}()
		build()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
