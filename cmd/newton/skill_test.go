package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/config"
)

// pluginCLI writes a fake CLI which installs the skill on « claude plugin » and records these calls.
func pluginCLI(t *testing.T) (bin string, calls func() string) {
	t.Helper()
	dir := t.TempDir()
	bin = filepath.Join(dir, "claude")
	writeExec(t, bin, "#!/bin/sh\nd='"+dir+"'\n"+`[ "$1" = plugin ] || { echo "1.0.0 (Claude Code)"; exit 0; }
echo "$*" >> "$d/appels"
case "$2" in
install) mkdir -p "$d/skills/frontend-design"
  printf -- '---\nname: frontend-design\n---\nSKILL\n' > "$d/skills/frontend-design/SKILL.md";;
list) echo '[{"id":"frontend-design@claude-plugins-official","installPath":"'"$d"'"}]';;
esac
`)
	return bin, func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "appels"))
		return string(b)
	}
}

func skillConfig(t *testing.T, bin string) config.Config {
	return config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: bin, GhBin: "gh-absent", KeepDesignSkill: true}
}

func TestDesignSkillIsInstalledAtStart(t *testing.T) {
	t.Parallel()
	bin, _ := pluginCLI(t)
	cfg := skillConfig(t, bin)
	_, stop := start(t, cfg)
	defer stop()
	waitFor(t, "copie du skill", func() bool {
		b, _ := os.ReadFile(filepath.Join(cfg.DataDir, "skills", "frontend-design.md"))
		return strings.Contains(string(b), "SKILL")
	})
}

func TestNoDesignSkillKeeperWithoutKeepDesignSkill(t *testing.T) {
	t.Parallel()
	bin, calls := pluginCLI(t)
	cfg := skillConfig(t, bin)
	cfg.KeepDesignSkill = false
	_, stop := start(t, cfg)
	time.Sleep(500 * time.Millisecond)
	stop()
	if c := calls(); c != "" {
		t.Fatal("appels :", c)
	}
}

func TestTestInstanceNeverInstallsTheDesignSkill(t *testing.T) {
	// Not parallel: prepareTest changes the environment of the process.
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", "")
	t.Setenv("FAKECLAUDE_RECORD_DIR", "")
	bin, calls := pluginCLI(t)
	cfg := skillConfig(t, bin)
	cfg.Test = true
	_, stop := start(t, cfg)
	time.Sleep(500 * time.Millisecond)
	stop()
	if c := calls(); c != "" {
		t.Fatal("appels :", c)
	}
}

// The real executable installs the skill without being asked: main() turns it on.
func TestBinaryInstallsTheDesignSkill(t *testing.T) {
	t.Parallel()
	bin, calls := pluginCLI(t)
	cmd := exec.Command(buildNewton(t), "serve", "--data", t.TempDir(), "--addr", freeAddr(t))
	cmd.Env = append(os.Environ(), "NEWTON_CLAUDE_BIN="+bin)
	startMu.Lock()
	defer startMu.Unlock() // until the instance has called the CLI
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(os.Interrupt)
		cmd.Wait()
	})
	waitFor(t, "installation lancée", func() bool { return strings.Contains(calls(), "plugin install") })
}
