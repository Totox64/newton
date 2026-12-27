package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests of this file run the test binary again, with a temporary directory of their own, on a « victim » test.
const (
	victimEnv       = "NEWTON_TESTS_VICTIM"        // what the victim does
	victimReportEnv = "NEWTON_TESTS_VICTIM_REPORT" // where the victim writes, outside its temporary directory
)

func victimMode(t *testing.T) string {
	t.Helper()
	mode := os.Getenv(victimEnv)
	if mode == "" {
		t.Skip("test victime : lancé seulement par les tests de la racine temporaire")
	}
	return mode
}

type victim struct {
	cmd    *exec.Cmd
	tmp    string // its TMPDIR
	report string
	out    *syncBuffer
	done   chan struct{}
}

// startVictim runs the test binary on the tests matching run, with tmp as temporary directory.
func startVictim(t *testing.T, tmp, mode, run string, args ...string) *victim {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	v := &victim{tmp: tmp, report: t.TempDir(), out: &syncBuffer{}, done: make(chan struct{})}
	v.cmd = exec.Command(exe, append([]string{"-test.run=" + run, "-test.v", "-test.parallel=2"}, args...)...)
	v.cmd.Stdout, v.cmd.Stderr = v.out, v.out
	v.cmd.WaitDelay = 2 * time.Second
	for _, kv := range os.Environ() {
		// Without XDG_RUNTIME_DIR, the sockets of the victim stay in its own root.
		if !strings.HasPrefix(kv, "XDG_RUNTIME_DIR=") && !strings.HasPrefix(kv, "TMPDIR=") {
			v.cmd.Env = append(v.cmd.Env, kv)
		}
	}
	v.cmd.Env = append(v.cmd.Env, "TMPDIR="+tmp, victimEnv+"="+mode, victimReportEnv+"="+v.report)
	if err := v.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		v.cmd.Wait()
		close(v.done)
	}()
	t.Cleanup(func() {
		v.cmd.Process.Kill()
		<-v.done
	})
	return v
}

// exit waits for the end of the victim and returns its exit code.
func (v *victim) exit(t *testing.T, limit time.Duration) int {
	t.Helper()
	select {
	case <-v.done:
		return v.cmd.ProcessState.ExitCode()
	case <-time.After(limit):
		t.Fatalf("la victime ne s'arrête pas :\n%s", v.out.String())
		return 0
	}
}

func entries(t *testing.T, dir string) (names []string) {
	t.Helper()
	all, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		names = append(names, e.Name())
	}
	return names
}

// TestRootVictim checks what a test sees of its root, then passes or fails.
func TestRootVictim(t *testing.T) {
	t.Parallel()
	mode := victimMode(t)
	root := os.TempDir()
	if !rootName.MatchString(filepath.Base(root)) {
		t.Fatal("TMPDIR n'est pas une racine :", root)
	}
	if claude, err := exec.LookPath("claude"); err != nil || claude != filepath.Join(root, "bin", "claude") {
		t.Fatal("« claude » atteint :", claude, err)
	}
	if binDir != filepath.Join(root, "bin") || os.Getenv(rootEnv) != "" || os.Getenv("GOTMPDIR") != "" {
		t.Fatal(binDir, os.Getenv(rootEnv), os.Getenv("GOTMPDIR"))
	}
	if x := os.Getenv("XDG_RUNTIME_DIR"); x != filepath.Join(root, "x") {
		t.Fatal("XDG_RUNTIME_DIR :", x)
	}
	if dir := t.TempDir(); !strings.HasPrefix(dir, root+"/") {
		t.Fatal("t.TempDir() hors de la racine :", dir)
	}
	if mode == "fail" {
		t.Fatal("échec voulu")
	}
}

// A run which reaches its end leaves nothing and returns the exit code of its tests.
func TestRootRemovedAfterRun(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]int{"pass": 0, "fail": 1} {
		tmp := shortDir(t)
		v := startVictim(t, tmp, mode, "^TestRootVictim$")
		if code := v.exit(t, time.Minute); code != want || !strings.Contains(v.out.String(), "TestRootVictim") {
			t.Fatalf("%s : code %d\n%s", mode, code, v.out.String())
		}
		if left := entries(t, tmp); len(left) != 0 {
			t.Fatal(mode, "restes :", left)
		}
	}
}
