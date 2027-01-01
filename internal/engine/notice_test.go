package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"newton/internal/measure"
	"newton/internal/quota"
	"newton/internal/runner"
)

// hookUse is hook with the tool_use_id the CLI gives before and after a command.
func (h hooker) hookUse(use, command string) string {
	in, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_use_id": use,
		"tool_input": map[string]any{"command": command}})
	var out bytes.Buffer
	measure.Hook(bytes.NewReader(in), &out, h.sock, []string{"NEWTON_RUN=" + h.mark}, h.self)
	return updatedCommand(h.t, out.Bytes())
}

// after calls the hook of the CLI that follows a command and returns the text given to the agent, "" if none.
func (h hooker) after(use string) string {
	in, _ := json.Marshal(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_use_id": use})
	var out bytes.Buffer
	measure.AfterHook(bytes.NewReader(in), &out, h.sock, []string{"NEWTON_RUN=" + h.mark})
	if out.Len() == 0 {
		return ""
	}
	var o struct {
		H struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &o); err != nil {
		h.t.Error(err)
	}
	return o.H.Context
}

// kernel plays the counters of the memory cap in the fake sysfs: the one of the instance, and those of the groups of
// the commands.
type kernel struct {
	q     *qbench
	slice string // slice of the run
}

// limit writes the number of times the cap of the instance has been reached.
func (k kernel) limit(n int) {
	name := k.slice[:strings.LastIndex(k.slice, "-r")] + ".slice"
	dir := filepath.Join(k.q.sfs, userRoot, quota.SlicePath(name))
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "memory.events.local"), []byte(fmt.Sprintf("low 0\noom %d\n", n)), 0o644)
}

// command writes the group of a running command: below counts the caps set under it that were reached, kills the processes
// stopped in it. peak "" leaves memory.peak absent.
func (k kernel) command(tok, peak string, below, kills int) {
	files := map[string]string{"cpu.stat": "usage_usec 1000\n",
		"memory.events": fmt.Sprintf("low 0\noom %d\noom_kill %d\n", below, kills)}
	if peak != "" {
		files["memory.peak"] = peak + "\n"
	}
	k.q.holdGroup(k.slice, tok, true, files)
}

// heldCommand is a rewritten command whose shell waits for the test before it ends.
type heldCommand struct {
	t    *testing.T
	k    kernel
	tok  string
	gate string
	c    *exec.Cmd
	out  *bytes.Buffer
}

// holdCommand starts a command that waits for the gate, then runs then. Its group exists, as Join makes it, and it
// returns once Newton has taken the shell in charge: the counters written afterwards are those of a running command.
func holdCommand(t *testing.T, k kernel, h hooker, use, then string) (heldCommand, string) {
	t.Helper()
	dir := t.TempDir()
	gate, started := filepath.Join(dir, "gate"), filepath.Join(dir, "started")
	// A named pipe: Newton refuses a « sleep » mixed with other commands.
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Error(err)
	}
	upd := h.hookUse(use, "touch "+started+"; read x < "+gate+"; "+then+" #w3")
	if upd == "" {
		t.Error("no token")
		return heldCommand{}, ""
	}
	tok := tokenOf(t, upd)
	k.command(tok, "", 0, 0)
	c := heldCommand{t: t, k: k, tok: tok, gate: gate, c: exec.Command("sh", "-c", upd), out: &bytes.Buffer{}}
	c.c.Stdout, c.c.Stderr = c.out, c.out
	if err := c.c.Start(); err != nil {
		t.Error(err)
	}
	t.Cleanup(func() { c.c.Process.Kill() })
	waitFor(t, "command started", func() bool { _, err := os.Stat(started); return err == nil })
	return c, tok
}

// end lets the shell finish and returns the output and the error of the command.
func (c heldCommand) end() (string, error) {
	os.WriteFile(c.gate, []byte("go\n"), 0o600) // waits for the shell to open the pipe
	err := c.c.Wait()
	c.empty()
	return c.out.String(), err
}

// empty marks the group as left by all its processes: the measure can be written.
func (c heldCommand) empty() {
	os.WriteFile(c.k.q.groupFile(c.k.slice, c.tok, "cgroup.events"), []byte("populated 0\n"), 0o644)
}

// capped plays one agent under a fake memory cap of 50 % of 16 GiB, whose instance counter starts at zero.
func capped(t *testing.T, script func(q *qbench, k kernel, h hooker)) *qbench {
	t.Helper()
	var once, played atomic.Bool
	var q *qbench
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		k := kernel{q, sliceOf(sp)}
		k.limit(0)
		script(q, k, h)
		played.Store(true)
	})
	t.Cleanup(func() {
		if !played.Load() && !t.Failed() {
			t.Error("scenario not played")
		}
	})
	q.ticket(t, "feature", "A")
	return q
}

const noticeStart = "Newton : la mémoire a manqué pendant cette commande. Processus de la commande tués par le plafond mémoire : "

func TestNoticeSaysWhatTheCapDid(t *testing.T) {
	t.Parallel()
	q := capped(t, func(q *qbench, k kernel, h hooker) {
		c, tok := holdCommand(t, k, h, "u1", "echo out; exit 3")
		k.limit(2)
		k.command(tok, "8160437862", 0, 3)
		out, err := c.end()
		if out != "out\n" || err == nil || err.Error() != "exit status 3" {
			t.Errorf("the output of the command must not change: %q %v", out, err)
		}
		want := noticeStart + "3. Pic de RAM de la commande : 7,6 Go. " +
			"Part de mémoire commune à tous les agents : RAM 50 % = 8 Go ; d'autres agents ont pu en utiliser une partie. " +
			"Un échec de cette commande peut donc venir du manque de mémoire et non du code. " +
			"Ne la relance pas à l'identique : réduis d'abord la charge " +
			"(moins de tests ou de processus en parallèle, périmètre plus petit)."
		if got := h.after("u1"); got != want {
			t.Errorf("notice:\n%q\nwant:\n%q", got, want)
		}
		if got := h.after("u1"); got != "" {
			t.Errorf("given twice: %q", got)
		}
	})
	q.drain()
	// The measure and the count of the run are what they were.
	runs, _ := q.s.RunsByTicket(1)
	m := waitMeasures(t, q.s, runs[0].ID, 1)[0]
	if m.OOMKills == nil || *m.OOMKills != 3 || m.PeakBytes == nil || *m.PeakBytes != 8160437862 {
		t.Errorf("measure: %+v", m)
	}
	if n := q.e.PendingNoticesForTest(); n != 0 {
		t.Errorf("%d notice(s) left after the run", n)
	}
}

func TestNoticeForACommandThatSucceeds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ peak, want string }{
		"unknown peak": {"", "inconnu"},
		"small peak":   {"31457280", "30 Mo"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := capped(t, func(q *qbench, k kernel, h hooker) {
				cmd, tok := holdCommand(t, k, h, "u1", "true")
				k.limit(1)
				k.command(tok, c.peak, 0, 1)
				if _, err := cmd.end(); err != nil {
					t.Error(err)
				}
				got := h.after("u1")
				if !strings.HasPrefix(got, noticeStart+"1. Pic de RAM de la commande : "+c.want+". ") {
					t.Errorf("notice: %q", got)
				}
			})
			q.drain()
		})
	}
}

// The shell itself is killed: the agent is still told.
func TestNoticeWhenTheShellIsKilled(t *testing.T) {
	t.Parallel()
	q := capped(t, func(q *qbench, k kernel, h hooker) {
		cmd, tok := holdCommand(t, k, h, "u1", "true")
		k.limit(1)
		k.command(tok, "100", 0, 1)
		cmd.c.Process.Kill()
		cmd.c.Wait()
		cmd.empty()
		if got := h.after("u1"); !strings.HasPrefix(got, noticeStart+"1.") {
			t.Errorf("notice: %q", got)
		}
	})
	q.drain()
}

// Neither a nested cap, nor a stop in another command, nor a stop after the end of the shell gives a notice.
func TestNoNotice(t *testing.T) {
	t.Parallel()
	q := capped(t, func(q *qbench, k kernel, h hooker) {
		nested, tok := holdCommand(t, k, h, "nested", "true")
		k.command(tok, "100", 3, 1)
		nested.end()
		if got := h.after("nested"); got != "" {
			t.Errorf("nested cap: %q", got)
		}

		other, otherTok := holdCommand(t, k, h, "other", "true")
		hit, hitTok := holdCommand(t, k, h, "hit", "true")
		k.command(otherTok, "100", 0, 0)
		k.limit(1)
		k.command(hitTok, "100", 0, 1)
		other.end()
		hit.end()
		if got := h.after("other"); got != "" {
			t.Errorf("neighbour: %q", got)
		}
		if got := h.after("hit"); got == "" {
			t.Error("no notice for the command that was hit")
		}

		late, lateTok := holdCommand(t, k, h, "late", "true")
		k.command(lateTok, "100", 0, 0)
		os.WriteFile(late.gate, []byte("go\n"), 0o600)
		late.c.Wait() // the group stays populated: a process left in the background
		// The notice is ready once the points are back: the stop comes after.
		waitFor(t, "points back", func() bool { return q.e.SchedForTest().Used == 0 })
		k.limit(2)
		k.command(lateTok, "100", 0, 1)
		if got := h.after("late"); got != "" {
			t.Errorf("stop after the end of the shell: %q", got)
		}
		late.empty()

		start := time.Now()
		if got := h.after("never asked"); got != "" || time.Since(start) > time.Second {
			t.Errorf("unknown tool use: %q after %s", got, time.Since(start))
		}
	})
	q.drain()
}

// Without a cap there is no group, hence no notice.
func TestNoNoticeWithoutACap(t *testing.T) {
	t.Parallel()
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		upd := h.hookUse("u1", "true")
		if upd == "" {
			return
		}
		runShell(t, upd)
		if got := h.after("u1"); got != "" {
			t.Errorf("notice: %q", got)
		}
		played.Store(true)
	})
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scenario not played")
	}
}

// A command that is hit and then stopped after 60 minutes: both messages reach the agent.
func TestNoticeAndLongestDuration(t *testing.T) {
	t.Parallel()
	q := capped(t, func(q *qbench, k kernel, h hooker) {
		started := filepath.Join(t.TempDir(), "started")
		// exec: killing the shell leaves no child behind, as the fake sysfs has no cgroup.kill.
		upd := h.hookUse("u1", "touch "+started+"; exec tail -f /dev/null #w3")
		tok := tokenOf(t, upd)
		k.command(tok, "", 0, 0)
		done := output(t, upd)
		waitFor(t, "command started", func() bool { _, err := os.Stat(started); return err == nil })
		k.limit(1)
		k.command(tok, "100", 0, 1)
		if out := stopped(t, done); !strings.Contains(out, "Newton : commande arrêtée au bout de 60 min, la durée maximale d'une commande.") {
			t.Errorf("output: %q", out)
		}
		if got := h.after("u1"); !strings.HasPrefix(got, noticeStart+"1.") {
			t.Errorf("notice: %q", got)
		}
		heldCommand{k: k, tok: tok}.empty()
	})
	q.e.SetMaxCommandForTest(maxTest)
	q.drain()
}

// The settings of the agents call after-hook after each Bash command, whether it succeeded or failed.
func TestSettingsFileDeclaresAfterHooks(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	path, err := b.e.SettingsFileForTest()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var v struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct {
				Type, Command string
				Timeout       int
			}
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Hooks) != 3 {
		t.Fatalf("%+v", v.Hooks)
	}
	for _, event := range []string{"PostToolUse", "PostToolUseFailure"} {
		got := v.Hooks[event]
		if len(got) != 1 || got[0].Matcher != "Bash" || len(got[0].Hooks) != 1 {
			t.Fatalf("%s: %+v", event, got)
		}
		h := got[0].Hooks[0]
		if h.Type != "command" || h.Timeout != 10 || !strings.HasSuffix(h.Command, " after-hook '"+b.e.MeasureSockForTest()+"'") {
			t.Fatalf("%s: %+v", event, h)
		}
	}
}
