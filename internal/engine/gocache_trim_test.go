package engine_test

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/runner"
)

// oldCacheFile writes a cache file of 64 KiB, unused for long enough to be removed at any time.
func oldCacheFile(t *testing.T, b *bench, name string) string {
	t.Helper()
	path := filepath.Join(b.data, "go-cache", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, 64<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-5 * time.Hour)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	return path
}

func wantRemoved(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("toujours là :", path, err)
	}
}

func TestGoCacheIsTrimmedWhenARunEnds(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"réussite", "échec", "arrêt"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			b.happy()
			b.e.SetGoCacheLimitForTest(0)
			if end == "échec" {
				b.f.set("analyste", runner.Result{IsError: true, Text: "plantage"})
			}
			tk := b.ticket(t, "feature", "A")
			path := oldCacheFile(t, b, "00/big-a")
			if end == "arrêt" {
				release := b.f.hold()
				defer release()
				ctx, cancel := context.WithCancel(context.Background())
				b.e.Tick(ctx)
				for deadline := time.Now().Add(10 * time.Second); len(b.f.all()) == 0; sleepShort() {
					if time.Now().After(deadline) {
						t.Fatal("agent non lancé")
					}
				}
				cancel()
				b.e.Wait()
				if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].Status != "interrupted" {
					t.Fatalf("%+v", runs)
				}
			} else {
				b.drain()
			}
			wantRemoved(t, path)
		})
	}
}

func TestGoCacheUnderItsLimitIsKept(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.ticket(t, "feature", "A")
	path := oldCacheFile(t, b, "00/small-a")
	b.drain()
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestGoCacheIsTrimmedAtStartup(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.e.SetGoCacheLimitForTest(0)
	path := oldCacheFile(t, b, "00/big-a")
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	b.e.Wait()
	wantRemoved(t, path)
}

func TestTicketsMoveOnDuringATrim(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	entered, release := make(chan struct{}), make(chan struct{})
	var trims atomic.Int32
	b.e.SetGoCacheTrimForTest(func(context.Context) (int64, error) {
		if trims.Add(1) == 1 {
			close(entered)
			<-release
		}
		return 0, nil
	})
	b.ticket(t, "feature", "A")
	b.e.Tick(context.Background())
	<-entered
	b.ticket(t, "feature", "B")
	if n := b.e.Tick(context.Background()); n == 0 {
		t.Fatal("aucun lancement pendant la réduction")
	}
	for deadline := time.Now().Add(10 * time.Second); len(b.f.callsOf("analyste")) < 2; sleepShort() {
		if time.Now().After(deadline) {
			t.Fatal("le second ticket n'avance pas")
		}
	}
	close(release)
	b.e.Wait()
	// The runs ended during the first trim asked for another one, only one at a time.
	if n := trims.Load(); n < 2 {
		t.Fatal(n, "réductions")
	}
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

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestGoCacheTrimFailureIsLoggedAndRetried(t *testing.T) {
	t.Parallel()
	skipIfRightsAreIgnored(t)
	b := newBench(t)
	b.happy()
	logs := &syncBuffer{}
	d := b.deps()
	d.Log = slog.New(slog.NewTextHandler(logs, nil))
	b.e = engine.New(d)
	b.e.SetGoCacheLimitForTest(0)
	path := oldCacheFile(t, b, "00/stuck-a")
	os.Chmod(filepath.Dir(path), 0o500)
	t.Cleanup(func() { os.Chmod(filepath.Dir(path), 0o700) })
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if !strings.Contains(logs.String(), "réduction du cache Go des agents") || !strings.Contains(logs.String(), "échec(s)") {
		t.Fatal(logs.String())
	}
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) == 0 || runs[0].Status != "done" {
		t.Fatalf("%+v", runs)
	}
	os.Chmod(filepath.Dir(path), 0o700)
	b.ticket(t, "feature", "B")
	b.drain()
	wantRemoved(t, path)
}

func TestStoppingTheEngineCancelsATrim(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	entered := make(chan struct{})
	b.e.SetGoCacheTrimForTest(func(ctx context.Context) (int64, error) {
		close(entered)
		<-ctx.Done()
		return 0, ctx.Err()
	})
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		b.e.Run(ctx)
		close(stopped)
	}()
	<-entered
	cancel()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("l'arrêt attend la réduction")
	}
}

// usedAgo writes a cache file last used age ago.
func usedAgo(t *testing.T, b *bench, name string, age time.Duration) string {
	t.Helper()
	path := oldCacheFile(t, b, name)
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGoCacheLimitIsFiveGigabytes(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	if n := b.e.GoCacheLimitForTest(); n != 5*1024*1024*1024 {
		t.Fatal(n)
	}
}

// Go dates a file it uses at most once an hour: a cache unused for 24 hours is known to be so after 25.
func TestUnusedGoCacheIsRemovedAtStartup(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	unused := usedAgo(t, b, "00/unused-a", 26*time.Hour)
	b.restart(t)
	wantRemoved(t, unused)
	used := usedAgo(t, b, "00/used-a", 24*time.Hour+30*time.Minute)
	b.restart(t)
	if _, err := os.Stat(used); err != nil {
		t.Fatal(err)
	}
}

func TestGoCacheIsRemovedWhenItsTermComes(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	// The term comes in two seconds, with no run to end.
	path := usedAgo(t, b, "00/soon-a", 25*time.Hour-2*time.Second)
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	b.e.Wait()
	b.drain()
	if _, err := os.Stat(path); err != nil {
		t.Fatal("supprimé avant l'échéance :", err)
	}
	time.Sleep(2100 * time.Millisecond)
	b.drain()
	wantRemoved(t, path)
}
