package runner_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/runner"
)

func TestParseCostKind(t *testing.T) {
	msg := assistant("a", 10, 20, 0, 0)
	first := resultLine(0.35, 10, 20, 0, 0)
	for name, c := range map[string]struct {
		lines []string
		kind  string
		cost  float64
	}{
		"cut before any result":       {[]string{initLine, msg}, runner.CostUnknown, 0},
		"nothing received":            {nil, runner.CostUnknown, 0},
		"complete":                    {[]string{initLine, msg, first}, "", 0.35},
		"free":                        {[]string{initLine, resultLine(0, 0, 0, 0, 0)}, "", 0},
		"cut after a result":          {[]string{initLine, msg, first}, "", 0.35},
		"new turn, only announced":    {[]string{msg, first, initLine}, runner.CostMinimum, 0.35},
		"new turn, a message":         {[]string{msg, first, assistant("b", 1, 2, 0, 0)}, runner.CostMinimum, 0.35},
		"covered message again":       {[]string{msg, first, msg}, "", 0.35},
		"second turn completed":       {[]string{msg, first, initLine, assistant("b", 1, 2, 0, 0), resultLine(0.4, 1, 2, 0, 0)}, "", 0.4},
		"status event after a result": {[]string{msg, first, `{"type":"system","subtype":"status"}`}, "", 0.35},
	} {
		r, _ := parseLines(c.lines...)
		if r.CostKind != c.kind || r.CostUSD != c.cost {
			t.Errorf("%s: %q %v, want %q %v", name, r.CostKind, r.CostUSD, c.kind, c.cost)
		}
	}
}

// writingCLI returns a CLI that writes the given lines, then runs the given shell command.
func writingCLI(t *testing.T, then string, lines ...string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\ncat <<'FIN'\n" + strings.Join(lines, "\n") + "\nFIN\n" + then + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestRunCutKeepsConsumption(t *testing.T) {
	msg := assistant("a", 10, 20, 300, 40)
	want := runner.Usage{Input: 10, Output: 20, CacheRead: 300, CacheCreation: 40}
	for name, c := range map[string]struct {
		then    string
		timeout time.Duration
		cancel  bool
		err     error
	}{
		"timeout":   {then: "sleep 5", timeout: time.Second, err: runner.ErrTimeout},
		"canceled":  {then: "sleep 5", cancel: true, err: runner.ErrCanceled},
		"SIGKILL":   {then: "kill -9 $$", err: runner.ErrKilled},
		"exit code": {then: "exit 3", err: runner.ErrNoResult},
	} {
		s := spec
		s.Binary, s.WorkDir, s.Timeout = writingCLI(t, c.then, initLine, msg), t.TempDir(), c.timeout
		ctx, cancel := context.WithCancel(t.Context())
		if c.cancel {
			time.AfterFunc(time.Second, cancel)
		}
		r, err := runner.Run(ctx, s)
		cancel()
		if !errors.Is(err, c.err) || r.Usage != want || r.CostKind != runner.CostUnknown || r.CostUSD != 0 {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
}

// A CLI that never started consumed nothing: its cost is known to be zero.
func TestRunNotStartedCostsNothing(t *testing.T) {
	s := spec
	s.Binary, s.WorkDir = filepath.Join(t.TempDir(), "absent"), t.TempDir()
	r, err := runner.Run(t.Context(), s)
	if err == nil || r.CostKind != "" || r.CostUSD != 0 {
		t.Fatal(r, err)
	}
}

// Behind a wrapper (systemd-run, then sh), the start succeeds even when the CLI cannot be executed:
// the shell then exits with 126 or 127 without writing anything.
func TestRunNotExecutedBehindWrapperCostsNothing(t *testing.T) {
	dir := t.TempDir()
	notExecutable := filepath.Join(dir, "claude")
	if err := os.WriteFile(notExecutable, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, bin := range map[string]string{"absent": filepath.Join(dir, "absent"), "not executable": notExecutable} {
		s := spec
		s.Binary, s.WorkDir, s.Wrap = bin, t.TempDir(), []string{"sh", "-c", `exec "$@"`, "newton-agent"}
		r, err := runner.Run(t.Context(), s)
		if !errors.Is(err, runner.ErrNoResult) || r.CostKind != "" || r.CostUSD != 0 {
			t.Errorf("%s: %q %v", name, r.CostKind, err)
		}
	}
}

// A CLI that ran stays of unknown cost, whatever its exit code.
func TestRunExecutedWithoutResultStaysUnknown(t *testing.T) {
	for name, c := range map[string]struct {
		then  string
		lines []string
	}{
		"exit 127 after output": {"exit 127", []string{initLine}},
		"exit 126 after output": {"exit 126", []string{initLine}},
		"exit 1, no output":     {"exit 1", nil},
	} {
		s := spec
		s.Binary, s.WorkDir = writingCLI(t, c.then, c.lines...), t.TempDir()
		if len(c.lines) == 0 {
			// writingCLI would still write an empty line.
			if err := os.WriteFile(s.Binary, []byte("#!/bin/sh\n"+c.then+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		r, err := runner.Run(t.Context(), s)
		if !errors.Is(err, runner.ErrNoResult) || r.CostKind != runner.CostUnknown {
			t.Errorf("%s: %q %v", name, r.CostKind, err)
		}
	}
}
