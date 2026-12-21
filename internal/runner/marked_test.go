package runner_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"newton/internal/runner"
)

// alive dit si le processus pid existe encore (un processus zombie compte comme arrêté).
func alive(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	f := strings.Fields(string(b))
	return len(f) > 2 && f[2] != "Z"
}

// readPid attend qu'un fichier contienne un pid.
func readPid(t *testing.T, path string) int {
	t.Helper()
	for i := 0; i < 100; i++ {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("pid jamais écrit")
	return 0
}

// waitDead attend qu'un processus disparaisse.
func waitDead(pid int) bool {
	for i := 0; i < 100; i++ {
		if !alive(pid) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// mark rend un marqueur aléatoire : un marqueur fixe pourrait être celui d'un vrai agent de la machine.
func mark(t *testing.T) string {
	var b [8]byte
	rand.Read(b[:])
	return "test-" + hex.EncodeToString(b[:])
}

func runWithShell(t *testing.T, shell string, mark string, timeout time.Duration) (runner.Result, error) {
	t.Helper()
	script, _ := filepath.Abs("testdata/ok.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script)
	t.Setenv("FAKECLAUDE_SHELL", shell)
	s := spec
	s.Binary, s.WorkDir, s.Mark, s.Timeout = buildFake(t), t.TempDir(), mark, timeout
	return runner.Run(context.Background(), s)
}

// Review Focus 1 : un serveur laissé en arrière-plan par l'agent est arrêté avec lui.
func TestRunKillsBackgroundChildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	if _, err := runWithShell(t, "sleep 300 & echo $! > "+pidFile, mark(t), 0); err != nil {
		t.Fatal(err)
	}
	pid := readPid(t, pidFile)
	if !waitDead(pid) {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("le processus laissé en arrière-plan tourne encore")
	}
}

// Un processus détaché de son groupe (setsid) est retrouvé par le marqueur de l'exécution.
func TestRunKillsDetachedMarked(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	if _, err := runWithShell(t, "setsid sleep 300 & echo $! > "+pidFile, mark(t), 0); err != nil {
		t.Fatal(err)
	}
	pid := readPid(t, pidFile)
	if !waitDead(pid) {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("le processus détaché tourne encore")
	}
}

func TestRunKillsOnTimeout(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	t.Setenv("FAKECLAUDE_SLEEP_MS", "5000")
	_, err := runWithShell(t, "setsid sleep 300 & echo $! > "+pidFile, mark(t), 300*time.Millisecond)
	if !errors.Is(err, runner.ErrTimeout) {
		t.Fatal(err)
	}
	pid := readPid(t, pidFile)
	if !waitDead(pid) {
		syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("le processus détaché survit au délai dépassé")
	}
}

func TestKillMarkedSparesOthers(t *testing.T) {
	m := mark(t)
	cmd := exec.Command("sleep", "300")
	cmd.Env = append(os.Environ(), "NEWTON_RUN="+m)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	t.Cleanup(func() { cmd.Process.Kill() })
	for _, other := range []string{m[:len(m)-1], m + "3", ""} {
		runner.KillMarked(other)
		time.Sleep(50 * time.Millisecond)
		select {
		case <-done:
			t.Fatalf("processus marqué %s arrêté par le marqueur %q", m, other)
		default:
		}
	}
	if n, err := runner.KillMarked(m); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("processus marqué non arrêté")
	}
}

func TestCommandSetsMark(t *testing.T) {
	s := spec
	s.Mark = "42"
	cmd := runner.Command(context.Background(), s, nil)
	if !slicesContains(cmd.Env, "NEWTON_RUN=42") {
		t.Fatal(cmd.Env)
	}
	s.Mark = ""
	for _, kv := range runner.Command(context.Background(), s, nil).Env {
		if strings.HasPrefix(kv, "NEWTON_RUN=") {
			t.Fatal("marqueur vide transmis")
		}
	}
}

func slicesContains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
