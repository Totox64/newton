package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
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

// TestMain runs either the supervisor, which owns the root of the run, or its child, which runs the tests under
// that root (testroot_test.go).
func TestMain(m *testing.M) {
	// Relaunched by browserCommand: this process is a browser guard, not a test run.
	if os.Getenv(guardEnv) != "" {
		os.Exit(runGuard(os.Args[1:]))
	}
	// Started by a test which needs a process: this one only waits to be stopped.
	if os.Getenv(sleeperEnv) != "" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	root := os.Getenv(rootEnv)
	if root == "" {
		os.Exit(supervise())
	}
	// A test binary started by a test gets its own supervisor.
	if err := os.Unsetenv(rootEnv); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binDir = filepath.Join(root, "bin")
	os.Exit(m.Run())
}
