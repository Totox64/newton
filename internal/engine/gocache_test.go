package engine_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"newton/internal/runner"
)

// goCacheOf returns the GOCACHE given to a run.
func goCacheOf(t *testing.T, sp runner.Spec) (dir string) {
	t.Helper()
	for _, kv := range sp.Env {
		if v, ok := strings.CutPrefix(kv, "GOCACHE="); ok {
			dir = v
		}
	}
	if dir == "" {
		t.Fatalf("%s sans GOCACHE : %v", agentOf(sp), sp.Env)
	}
	return dir
}

func TestAllAgentsShareTheReservedGoCache(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.sheetless() // the Scout runs
	b.drain()
	audit := auditBench(t)
	audit.f.set("auditeur", audited())
	audit.start(t)
	audit.e.Tick(context.Background())
	audit.e.Wait()
	calls := b.f.all()
	if len(b.f.callsOf("analyste")) != 2 || len(b.f.callsOf("eclaireur")) == 0 || len(audit.f.callsOf("auditeur")) != 1 {
		t.Fatalf("%d appels", len(calls))
	}
	if got := goCacheOf(t, audit.f.all()[0]); got != filepath.Join(audit.data, "go-cache") {
		t.Fatal(got)
	}
	want := filepath.Join(b.data, "go-cache")
	for _, c := range calls {
		if got := goCacheOf(t, c); got != want {
			t.Errorf("%s : %s", agentOf(c), got)
		}
	}
	fi, err := os.Stat(want)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatal(fi, err)
	}
	// Another data directory (test instance) has a cache of its own.
	b2 := newBench(t)
	b2.happy()
	b2.ticket(t, "feature", "A")
	b2.drain()
	if got := goCacheOf(t, b2.f.all()[0]); got != filepath.Join(b2.data, "go-cache") || got == want {
		t.Fatal(got)
	}
}

// The command built by the runner, with a GOCACHE already in Newton's environment.
func TestAgentBuildsStayOutOfTheInheritedGoCache(t *testing.T) {
	t.Parallel()
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go introuvable :", err)
	}
	b := newBench(t)
	b.happy()
	b.ticket(t, "feature", "A")
	b.drain()
	spec := b.f.all()[0]
	inherited, module := t.TempDir(), t.TempDir()
	cmd := runner.Command(context.Background(), spec, append(os.Environ(), "GOCACHE="+inherited))
	env := append(slices.Clip(cmd.Env), "GOFLAGS=", "GOWORK=off", "GOTOOLCHAIN=local")
	run := func(args ...string) string {
		c := exec.Command(gobin, args...)
		c.Dir, c.Env = module, env
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("go %v : %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if got := run("env", "GOCACHE"); got != filepath.Join(b.data, "go-cache") {
		t.Fatal(got)
	}
	if testing.Short() {
		return
	}
	os.WriteFile(filepath.Join(module, "go.mod"), []byte("module essai\n\ngo 1.24\n"), 0o600)
	os.WriteFile(filepath.Join(module, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600)
	run("build", "-o", filepath.Join(t.TempDir(), "essai"), ".")
	if left, _ := os.ReadDir(inherited); len(left) != 0 {
		t.Fatal("cache hérité alimenté :", left)
	}
	if made, _ := os.ReadDir(filepath.Join(b.data, "go-cache")); len(made) == 0 {
		t.Fatal("cache réservé vide")
	}
}

// A reserved directory that cannot be prepared fails the run: never a fallback to the personal cache.
func TestRunFailsWithoutItsGoCache(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	if err := os.Symlink(t.TempDir(), filepath.Join(b.data, "go-cache")); err != nil {
		t.Fatal(err)
	}
	tk := b.ticket(t, "feature", "A")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.HasPrefix(got.Error, "cache Go des agents : ") {
		t.Fatalf("%+v", got)
	}
	if n := len(b.f.all()); n != 0 {
		t.Fatal(n, "agents lancés")
	}
}
