// Package skill installs the frontend-design skill with the plugin tool of the Claude CLI, keeps it up to date and
// gives its text, which Newton writes into the Designer's brief.
package skill

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"newton/internal/runner"
)

// Interval separates two checks.
const Interval = 2 * time.Hour

const (
	commandTimeout = 3 * time.Minute
	maxSize        = 256 << 10
	errorMax       = 2000 // bytes kept of the output of a failed command

	marketplace    = "claude-plugins-official"
	marketplaceURL = "https://github.com/anthropics/claude-plugins-official.git" // HTTPS: no SSH key needed
	plugin         = "frontend-design@" + marketplace
)

// State says how much the text given by Skill can be trusted.
type State int

const (
	Unasked State = iota // zero value: the skill was not looked up
	Missing              // no version was ever fetched
	Current
	Stale // an earlier version: the last check failed
)

// Keeper installs and updates the skill in a configuration directory of its own, which no agent loads, and copies its
// text to <DataDir>/skills/frontend-design.md.
type Keeper struct {
	Bin     string // Claude CLI
	DataDir string
	// Exec runs the CLI (nil: the real command).
	Exec func(ctx context.Context, env []string, name string, args ...string) (stdout, stderr []byte, err error)
	Log  *slog.Logger // nil: slog.Default()

	interval time.Duration // zero: Interval; reduced in tests

	mu     sync.Mutex
	failed bool // the last check since Newton started failed
}

func (k *Keeper) copyPath() string { return filepath.Join(k.DataDir, "skills", "frontend-design.md") }

// Skill returns the text of the last version fetched. It reads a file only: no network, no CLI.
func (k *Keeper) Skill() (string, State) {
	text, err := read(k.copyPath())
	if err != nil {
		return "", Missing
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.failed {
		return text, Stale
	}
	return text, Current
}

// Run checks at once, then at every interval, until ctx is cancelled.
func (k *Keeper) Run(ctx context.Context) {
	every := k.interval
	if every == 0 {
		every = Interval
	}
	k.CheckNow(ctx)
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			k.CheckNow(ctx)
		}
	}
}

// CheckNow installs the published version and copies its text. A failure leaves the copy as it is; a stop
// (ctx cancelled) records nothing.
func (k *Keeper) CheckNow(ctx context.Context) {
	err := k.check(ctx)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		log := k.Log
		if log == nil {
			log = slog.Default()
		}
		log.Warn("mise à jour du skill frontend-design en échec", "erreur", err)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.failed = err != nil
}

func (k *Keeper) check(ctx context.Context) error {
	config := filepath.Join(k.DataDir, "skills", "claude")
	if err := os.MkdirAll(config, 0o700); err != nil {
		return err
	}
	env := append(runner.CleanEnv(os.Environ()), "CLAUDE_CONFIG_DIR="+config, "GIT_TERMINAL_PROMPT=0")
	var list []byte
	// « add » and « install » succeed again when already done; « update » only follows a new version number.
	for _, args := range [][]string{
		{"plugin", "marketplace", "add", marketplaceURL, "--sparse", ".claude-plugin", "plugins/frontend-design"},
		{"plugin", "marketplace", "update", marketplace},
		{"plugin", "install", plugin},
		{"plugin", "update", plugin},
		{"plugin", "list", "--json"},
	} {
		stdout, err := k.command(ctx, env, args)
		if err != nil {
			return err
		}
		list = stdout
	}
	var installed []struct {
		ID          string `json:"id"`
		InstallPath string `json:"installPath"`
	}
	if err := json.Unmarshal(list, &installed); err != nil {
		return fmt.Errorf("liste des plugins illisible : %w", err)
	}
	for _, p := range installed {
		if p.ID != plugin || p.InstallPath == "" {
			continue
		}
		text, err := read(filepath.Join(p.InstallPath, "skills", "frontend-design", "SKILL.md"))
		if err != nil {
			return err
		}
		return write(k.copyPath(), text)
	}
	return fmt.Errorf("plugin %s absent de la liste des plugins installés", plugin)
}

func (k *Keeper) command(ctx context.Context, env, args []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	execute := k.Exec
	if execute == nil {
		execute = run
	}
	stdout, stderr, err := execute(ctx, env, k.Bin, args...)
	if err != nil {
		out := strings.TrimSpace(string(stdout) + string(stderr))
		out = strings.ToValidUTF8(out[max(0, len(out)-errorMax):], "")
		return nil, fmt.Errorf("claude %s : %w\n%s", strings.Join(args, " "), err, out)
	}
	return stdout, nil
}

// run runs the CLI with an empty input. Its whole process group is killed on a stop: it starts git commands.
func run(ctx context.Context, env []string, name string, args ...string) ([]byte, []byte, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second // a process left by the CLI keeps its outputs open
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // the CLI itself succeeded
	}
	return stdout.Bytes(), stderr.Bytes(), err
}

// read returns the file at path if it is the frontend-design skill: a portal page or another file is refused.
func read(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxSize {
		return "", fmt.Errorf("%s : plus de %d octets", path, maxSize)
	}
	lines := strings.Split(string(b), "\n")
	if strings.TrimSpace(lines[0]) == "---" {
		named := false
		for _, line := range lines[1:] {
			switch strings.TrimRight(line, "\r ") {
			case "name: frontend-design":
				named = true
			case "---":
				if named {
					return string(b), nil
				}
				return "", fmt.Errorf("%s : ce n'est pas le skill frontend-design", path)
			}
		}
	}
	return "", fmt.Errorf("%s : ce n'est pas le skill frontend-design", path)
}

// write replaces the copy at once: the Designer may be reading it.
func write(path, text string) error {
	f, err := os.CreateTemp(filepath.Dir(path), "*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // nothing left to remove once renamed
	_, err = f.WriteString(text)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
