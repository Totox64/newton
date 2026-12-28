package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
)

// binDir holds the executables built once for the whole package.
var binDir string

// buildOnce builds pkg in binDir at the first call.
func buildOnce(pkg, name string) func() (string, error) {
	return sync.OnceValues(func() (string, error) {
		bin := filepath.Join(binDir, name)
		if out, err := exec.Command("go", "build", "-o", bin, pkg).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%s : %w", out, err)
		}
		return bin, nil
	})
}

var (
	fakeBinary   = buildOnce("newton/cmd/fakeclaude", "fakeclaude")
	newtonBinary = buildOnce("newton/cmd/newton", "newton")
)

// writeExec writes an executable script. A process forked by a parallel test while the file is open for writing
// would inherit the descriptor, and running the script would fail with "text file busy": ForkLock prevents it.
func writeExec(t *testing.T, path, content string) {
	t.Helper()
	syscall.ForkLock.RLock()
	err := os.WriteFile(path, []byte(content), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
}

// startMu starts one instance at a time: at startup, Newton removes the socket directories that have no active
// socket under $XDG_RUNTIME_DIR/newton, so two simultaneous startups could disturb each other.
var startMu sync.Mutex

// Le vrai exécutable de Newton, lancé hors --test, met à jour le « claude » qu'il trouve : les tests qui le
// démarrent (lanceur compris) ne doivent jamais atteindre celui de la machine. Un faux « claude » inerte est donc
// placé en tête du PATH de tout le paquet.
func TestMain(m *testing.M) {
	// Relaunched by browserCommand: this process is a browser guard, not a test run.
	if os.Getenv(guardEnv) != "" {
		os.Exit(runGuard(os.Args[1:]))
	}
	dir, err := os.MkdirTemp("", "claude-interdit-")
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
		binDir = dir
	}
	if err == nil {
		err = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
