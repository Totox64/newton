package engine_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newton/internal/measure"
	"newton/internal/runner"
)

const maxTest = time.Second

// pidFrom waits for a command to write the pid of its child into path.
func pidFrom(t *testing.T, path string) int {
	t.Helper()
	var pid int
	waitFor(t, "pid de l'enfant", func() bool {
		b, _ := os.ReadFile(path)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 0 && strings.HasSuffix(string(b), "\n")
	})
	return pid
}

// output runs the rewritten command as the CLI does and gives its output once every process holding it is gone.
func output(t *testing.T, upd string) <-chan string {
	t.Helper()
	done := make(chan string, 1)
	go func() {
		out, _ := exec.Command("sh", "-c", upd).CombinedOutput()
		done <- string(out)
	}()
	return done
}

func stopped(t *testing.T, done <-chan string) string {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(10 * time.Second):
		t.Error("commande jamais arrêtée")
		return ""
	}
}

// A command still running at the end of the longest duration is stopped with the processes it started: the agent is
// told, its points come back, the queue goes on and the measure is written. A command without weight too.
func TestLongCommandIsStopped(t *testing.T) {
	t.Parallel()
	pidFile := filepath.Join(t.TempDir(), "pid")
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		upd := h.hook("echo début; tail -f /dev/null & echo $! > " + pidFile + "; wait #w7")
		if upd == "" {
			return
		}
		began := time.Now()
		done := output(t, upd)
		child := pidFrom(t, pidFile)
		next := h.hook("true #w5") // 7 + 5 = 12 : waits for the stop
		if next == "" {
			return
		}
		if d := time.Since(began); d < maxTest-100*time.Millisecond {
			t.Errorf("file avancée après %s", d)
		}
		out := stopped(t, done)
		if !strings.Contains(out, "début\n") || !strings.Contains(out, "Newton : commande arrêtée au bout de 60 min") {
			t.Errorf("sortie : %q", out)
		}
		waitFor(t, "enfant arrêté", func() bool { return !measure.Running(child) })
		runShell(t, next)
		waitFor(t, "points rendus", func() bool { return b.e.SchedForTest().Used == 0 })

		light := h.hook("sleep 30") // no weight
		if light == "" {
			return
		}
		if out := stopped(t, output(t, light)); !strings.Contains(out, "commande arrêtée") {
			t.Errorf("sans poids : %q", out)
		}
		played.Store(true)
	})
	b.e.SetMaxCommandForTest(maxTest)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
	runs, _ := b.s.RunsByTicket(1)
	for _, m := range waitMeasures(t, b.s, runs[0].ID, 3) {
		if m.Weight != nil && *m.Weight == 7 && m.DurationMS < (maxTest-100*time.Millisecond).Milliseconds() {
			t.Errorf("mesure : %+v", m)
		}
	}
}

// The time spent in the queue is not part of the longest duration.
func TestQueueTimeIsNotPartOfTheLongestDuration(t *testing.T) {
	t.Parallel()
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		first := h.hook("sleep 0.8 #w9")
		if first == "" {
			return
		}
		firstDone := output(t, first)
		queued := h.hook("timeout 0.6 tail -f /dev/null; echo fini #w5") // waits about 0.8 s
		stopped(t, firstDone)
		if queued == "" {
			return
		}
		if out := stopped(t, output(t, queued)); out != "fini\n" {
			t.Errorf("sortie : %q", out)
		}
		played.Store(true)
	})
	b.e.SetMaxCommandForTest(maxTest)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}

// A shell that ends in time is never targeted, even when it leaves a server behind: with and without a cap.
func TestServerOfAFinishedShellSurvives(t *testing.T) {
	t.Parallel()
	scene := func(t *testing.T, h hooker, hold func(upd string)) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		upd := h.hook("tail -f /dev/null </dev/null >/dev/null 2>&1 & echo $! > " + pidFile + " #w3")
		if upd == "" {
			return
		}
		if hold != nil {
			hold(upd)
		}
		runShell(t, upd)
		server := pidFrom(t, pidFile)
		time.Sleep(maxTest + 500*time.Millisecond)
		if !measure.Running(server) {
			t.Error("serveur arrêté")
		}
		if p, err := os.FindProcess(server); err == nil {
			p.Kill()
		}
	}
	t.Run("sans plafond", func(t *testing.T) {
		var played atomic.Bool
		b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
			scene(t, h, nil)
			played.Store(true)
		})
		b.e.SetMaxCommandForTest(maxTest)
		b.ticket(t, "feature", "A")
		b.drain()
		if !played.Load() {
			t.Fatal("scénario non joué")
		}
	})
	t.Run("avec plafond", func(t *testing.T) {
		var once, played atomic.Bool
		var q *qbench
		q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
			if once.Swap(true) {
				return
			}
			var tok string
			scene(t, h, func(upd string) {
				tok = tokenOf(t, upd)
				q.holdGroup(sliceOf(sp), tok, true, map[string]string{"cgroup.kill": "", "cpu.stat": "usage_usec 0\n"})
			})
			if b, err := os.ReadFile(q.groupFile(sliceOf(sp), tok, "cgroup.kill")); err != nil || len(b) != 0 {
				t.Errorf("groupe arrêté : %q %v", b, err)
			}
			q.holdGroup(sliceOf(sp), tok, false, nil)
			played.Store(true)
		})
		q.e.SetMaxCommandForTest(maxTest)
		q.ticket(t, "feature", "A")
		q.drain()
		if !played.Load() {
			t.Fatal("scénario non joué")
		}
	})
}

// With a cap, the whole group is killed through cgroup.kill.
func TestLongCommandKillsItsGroup(t *testing.T) {
	t.Parallel()
	var once, played atomic.Bool
	var q *qbench
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		upd := h.hook("sleep 30 #w3")
		if upd == "" {
			return
		}
		tok := tokenOf(t, upd)
		q.holdGroup(sliceOf(sp), tok, true, map[string]string{"cgroup.kill": "", "cpu.stat": "usage_usec 0\n"})
		c, done := launch(t, upd)
		kill := q.groupFile(sliceOf(sp), tok, "cgroup.kill")
		waitFor(t, "groupe arrêté", func() bool {
			b, _ := os.ReadFile(kill)
			return string(b) == "1"
		})
		c.Process.Kill() // the fake cgroup kills nothing
		<-done
		q.holdGroup(sliceOf(sp), tok, false, nil)
		played.Store(true)
	})
	q.e.SetMaxCommandForTest(maxTest)
	q.ticket(t, "feature", "A")
	q.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}
