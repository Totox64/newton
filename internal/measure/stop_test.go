package measure_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/measure"
)

// pidIn waits for a process to write its pid into path.
func pidIn(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(path); err == nil && strings.HasSuffix(string(b), "\n") {
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
	}
	t.Fatal("pid jamais écrit")
	return 0
}

func gone(pid int) bool {
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if !measure.Running(pid) {
			return true
		}
	}
	return false
}

func TestWriteStderrReachesTheShellOutput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString("déjà écrit\n")
	cmd := exec.Command("sleep", "30")
	cmd.Stderr = f
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	if err := measure.WriteStderr(cmd.Process.Pid, "arrêt\n"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != "déjà écrit\narrêt\n" {
		t.Fatalf("%q", b)
	}
}

// A pipe nobody reads any more, or a full one, must not block Newton.
func TestWriteStderrNeverBlocks(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cmd := exec.Command("sleep", "30")
	cmd.Stderr = w
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	done := make(chan struct{})
	go func() {
		measure.WriteStderr(cmd.Process.Pid, string(bytes.Repeat([]byte("x"), 1<<20)))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("écriture bloquée")
	}
}

// KillShell stops the shell, its descendants (even detached into another session) and, when it leads its session, the
// processes of the session whose parent is already gone.
func TestKillShell(t *testing.T) {
	for _, leader := range []bool{false, true} {
		dir := t.TempDir()
		child, detached, orphan := filepath.Join(dir, "child"), filepath.Join(dir, "detached"), filepath.Join(dir, "orphan")
		script := "sleep 30 & echo $! > " + child + "\n" +
			"setsid sh -c 'echo $$ > " + detached + "; exec sleep 30' &\n" +
			"(sleep 30 & echo $! > " + orphan + ")\n" +
			"wait"
		args := []string{"sh", "-c", script}
		if leader {
			args = append([]string{"setsid"}, args...)
		}
		cmd := exec.Command(args[0], args[1:]...)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		pids := []int{pidIn(t, child), pidIn(t, detached), pidIn(t, orphan)}
		measure.KillShell(cmd.Process.Pid)
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("shell vivant")
		}
		if !gone(pids[0]) || !gone(pids[1]) {
			t.Errorf("session propre %v : descendants vivants", leader)
		}
		// Without a session of its own, a process whose parent has ended cannot be traced back to the shell.
		if leader && !gone(pids[2]) {
			t.Error("orphelin de la session vivant")
		}
		for _, pid := range pids {
			if p, err := os.FindProcess(pid); err == nil {
				p.Kill()
			}
		}
	}
}

func TestRunning(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if !gone(cmd.Process.Pid) { // zombie until Wait
		t.Error("un zombie est fini")
	}
	cmd.Wait()
	if measure.Running(cmd.Process.Pid) || !measure.Running(os.Getpid()) {
		t.Error("état faux")
	}
}
