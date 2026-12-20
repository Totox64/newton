package runner_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"newton/internal/runner"
)

// Après un arrêt brutal de Newton, ses agents lui survivent : ils sont reconnus à leur dossier de configuration.
func TestKillOrphans(t *testing.T) {
	root := filepath.Join(t.TempDir(), "subs")
	start := func(configDir string) *exec.Cmd {
		c := exec.Command("sleep", "60")
		c.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR="+configDir)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Process.Kill() })
		return c
	}
	orphan := start(filepath.Join(root, "1"))
	stranger := start(filepath.Join(t.TempDir(), "subs", "1")) // autre dossier de données
	lookalike := start(root + "-autre/1")                      // même début de chemin, autre dossier
	n, err := runner.KillOrphans(root)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	done := make(chan error, 1)
	go func() { done <- orphan.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("l'orphelin tourne encore")
	}
	for _, c := range []*exec.Cmd{stranger, lookalike} {
		if err := syscall.Kill(c.Process.Pid, 0); err != nil {
			t.Fatal("un processus étranger à ce dossier de données a été arrêté")
		}
	}
	if n, _ := runner.KillOrphans(root); n != 0 {
		t.Fatal("second passage :", n)
	}
}
