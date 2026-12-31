package skill

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func text(body string) string {
	return "---\nname: frontend-design\ndescription: d\n---\n\n" + body + "\n"
}

// fakeTool stands for « claude plugin »: it keeps the installed skill and fails the command named in fail.
type fakeTool struct {
	mu        sync.Mutex
	published string // SKILL.md installed by the next install or update
	install   string // installPath given by « plugin list »
	fail      string // the command holding this word fails
	calls     []string
	env       []string
}

func newFakeTool(t *testing.T, published string) *fakeTool {
	return &fakeTool{published: published, install: t.TempDir()}
}

func (f *fakeTool) exec(_ context.Context, env []string, name string, args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	command := strings.Join(args, " ")
	f.calls, f.env = append(f.calls, name+" "+command), env
	if f.fail != "" && strings.Contains(command, f.fail) {
		return nil, []byte("réseau injoignable"), errors.New("exit status 1")
	}
	switch {
	case strings.HasPrefix(command, "plugin install"), strings.HasPrefix(command, "plugin update"):
		dir := filepath.Join(f.install, "skills", "frontend-design")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, nil, err
		}
		return nil, nil, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(f.published), 0o600)
	case command == "plugin list --json":
		return []byte(`[{"id":"autre@builtin"},{"id":"frontend-design@claude-plugins-official","installPath":"` + f.install + `"}]`), nil, nil
	}
	return nil, nil, nil
}

func (f *fakeTool) set(published, fail string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.published, f.fail = published, fail
}

func (f *fakeTool) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func keeper(t *testing.T, f *fakeTool) *Keeper {
	return &Keeper{Bin: "claude", DataDir: t.TempDir(), Exec: f.exec, Log: slog.New(slog.DiscardHandler)}
}

func check(t *testing.T, k *Keeper, wantText string, want State) {
	t.Helper()
	got, state := k.Skill()
	if got != wantText || state != want {
		t.Fatalf("Skill() = %q, %v ; attendu %q, %v", got, state, wantText, want)
	}
}

func TestFirstInstallThenNewVersion(t *testing.T) {
	f := newFakeTool(t, text("v1"))
	k := keeper(t, f)
	check(t, k, "", Missing)
	k.CheckNow(context.Background())
	check(t, k, text("v1"), Current)
	want := []string{
		"claude plugin marketplace add https://github.com/anthropics/claude-plugins-official.git --sparse .claude-plugin plugins/frontend-design",
		"claude plugin marketplace update claude-plugins-official",
		"claude plugin install frontend-design@claude-plugins-official",
		"claude plugin update frontend-design@claude-plugins-official",
		"claude plugin list --json",
	}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("%q", f.calls)
	}
	if b, err := os.ReadFile(filepath.Join(k.DataDir, "skills", "frontend-design.md")); err != nil || string(b) != text("v1") {
		t.Fatalf("copie : %q %v", b, err)
	}
	f.set(text("v2"), "")
	k.CheckNow(context.Background())
	check(t, k, text("v2"), Current)
}

func TestEveryFailedCommand(t *testing.T) {
	for _, fail := range []string{"marketplace add", "marketplace update", "plugin install", "plugin update", "plugin list"} {
		t.Run(fail, func(t *testing.T) {
			f := newFakeTool(t, text("v1"))
			f.set(text("v1"), fail)
			k := keeper(t, f)
			k.CheckNow(context.Background())
			check(t, k, "", Missing)
			if last := f.calls[len(f.calls)-1]; !strings.Contains(last, fail) {
				t.Fatal("la vérification continue après l'échec :", f.calls)
			}
			f.set(text("v1"), "")
			k.CheckNow(context.Background())
			check(t, k, text("v1"), Current)
			f.set(text("v2"), fail)
			k.CheckNow(context.Background())
			check(t, k, text("v1"), Stale)
			f.set(text("v2"), "")
			k.CheckNow(context.Background())
			check(t, k, text("v2"), Current)
		})
	}
}

func TestInvalidTextIsRefused(t *testing.T) {
	for name, bad := range map[string]string{
		"sans en-tête":          "<html>portail</html>",
		"autre skill":           "---\nname: autre\n---\n",
		"nom hors de l'en-tête": "---\ndescription: d\n---\nname: frontend-design\n",
		"trop long":             text(strings.Repeat("a", 256<<10)),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeTool(t, text("v1"))
			k := keeper(t, f)
			k.CheckNow(context.Background())
			f.set(bad, "")
			k.CheckNow(context.Background())
			check(t, k, text("v1"), Stale)
		})
	}
}

// A copy left by an earlier start counts as current until the first check is over.
func TestCopyBeforeFirstCheck(t *testing.T) {
	k := &Keeper{DataDir: t.TempDir()}
	path := filepath.Join(k.DataDir, "skills", "frontend-design.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text("ancien")), 0o600); err != nil {
		t.Fatal(err)
	}
	check(t, k, text("ancien"), Current)
}

func TestEnvironment(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "secret")
	t.Setenv("ANTHROPIC_API_KEY", "secret")
	t.Setenv("CLAUDE_CONFIG_DIR", "/ailleurs")
	f := newFakeTool(t, text("v1"))
	k := keeper(t, f)
	k.CheckNow(context.Background())
	dir := filepath.Join(k.DataDir, "skills", "claude")
	var dirs []string
	for _, kv := range f.env {
		if strings.Contains(kv, "secret") {
			t.Error("token transmis :", kv)
		}
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			dirs = append(dirs, kv)
		}
	}
	if !slices.Equal(dirs, []string{"CLAUDE_CONFIG_DIR=" + dir}) || !slices.Contains(f.env, "GIT_TERMINAL_PROMPT=0") {
		t.Fatal(dirs)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatal(fi, err)
	}
}

func TestRunRepeats(t *testing.T) {
	if Interval != 2*time.Hour {
		t.Fatal(Interval)
	}
	f := newFakeTool(t, text("v1"))
	k := keeper(t, f)
	k.interval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { k.Run(ctx); close(done) }()
	deadline := time.Now().Add(10 * time.Second)
	for f.count() < 15 {
		if time.Now().After(deadline) {
			t.Fatal("pas de répétition :", f.count())
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

// Stopping during a slow command returns at once, even with a child process holding the outputs, and records nothing.
func TestStopDuringSlowCommand(t *testing.T) {
	dir := t.TempDir()
	bin, started := filepath.Join(dir, "claude"), filepath.Join(dir, "started")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ntouch '"+started+"'\nsleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	k := &Keeper{Bin: bin, DataDir: t.TempDir(), Log: slog.New(slog.DiscardHandler)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { k.Run(ctx); close(done) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("commande jamais lancée")
		}
	}
	began := time.Now()
	cancel()
	<-done
	if d := time.Since(began); d > 5*time.Second {
		t.Fatal("arrêt en", d)
	}
	if k.failed {
		t.Fatal("un arrêt n'est pas un échec")
	}
}
