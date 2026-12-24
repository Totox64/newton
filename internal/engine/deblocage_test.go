package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newton/internal/actweight"
	"newton/internal/measure"
	"newton/internal/runner"
)

// playOnce est scripted où seul le premier agent lancé joue le script.
func playOnce(t *testing.T, script func(b *bench, sp runner.Spec, h hooker)) *bench {
	t.Helper()
	var once atomic.Bool
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if !once.Swap(true) {
			script(b, sp, h)
		}
	})
	return b
}

// Critères 1, 2, 18 : les points d'une commande admise et jamais démarrée reviennent, l'agent tournant toujours, et la
// commande en file passe sans autre événement.
func TestNeverStartedCommandReturnsPoints(t *testing.T) {
	t.Parallel()
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		admitted := time.Now()
		if h.hook("jq . #w2") == "" { // refusée par le CLI : jamais démarrée
			return
		}
		passed := make(chan string, 1)
		go func() { passed <- h.hook("true #w9") }() // 2 + 9 = 11
		select {
		case upd := <-passed:
			if upd == "" || time.Since(admitted) < 300*time.Millisecond {
				t.Errorf("passée %q après %s", upd, time.Since(admitted))
			}
		case <-time.After(10 * time.Second):
			t.Error("la commande en file n'a pas passé")
			return
		}
		s := b.e.SchedForTest()
		if s.Used != 9 || len(s.Running) != 1 || s.Running[0].Weight != 9 {
			t.Errorf("état : %+v", s)
		}
		played.Store(true)
	})
	b.e.SetStartGraceForTest(400 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}

// Critère 4 : de deux commandes admises en parallèle, seuls les points de celle qui ne démarre pas sont rendus.
func TestOnlyNeverStartedParallelCommandReturnsPoints(t *testing.T) {
	t.Parallel()
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		upd := h.hook("sleep 2 #w3")
		if upd == "" || h.hook("jq . #w2") == "" {
			return
		}
		done := make(chan struct{})
		go func() { defer close(done); runShell(t, upd) }()
		defer func() { <-done }()
		time.Sleep(900 * time.Millisecond)
		s := b.e.SchedForTest()
		if s.Used != 3 || len(s.Running) != 1 || s.Running[0].Command != "sleep 2 #w3" {
			t.Errorf("état : %+v", s)
		}
		played.Store(true)
	})
	b.e.SetStartGraceForTest(400 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}

// Critères 3, 5 : une commande démarrée après la restitution de ses points est de nouveau comptée, même au-delà de la
// capacité, et mesurée.
func TestLateStartIsCountedAgain(t *testing.T) {
	t.Parallel()
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		late := h.hook("sleep 0.5 #w9")
		if late == "" {
			return
		}
		waitFor(t, "points rendus", func() bool { return len(b.e.SchedForTest().Running) == 0 })
		other := h.run("sleep 1.5 #w8")
		if other == nil {
			return
		}
		done := make(chan struct{})
		go func() { defer close(done); runShell(t, late) }()
		defer func() { <-done; other.Wait() }()
		waitFor(t, "commande tardive recomptée", func() bool {
			s := b.e.SchedForTest()
			return len(s.Running) == 2 && s.Used == 17 && s.Over
		})
		// Démarrée : elle garde ses points au-delà du délai.
		time.Sleep(300 * time.Millisecond)
		if s := b.e.SchedForTest(); len(s.Running) != 2 {
			t.Errorf("état : %+v", s)
		}
		played.Store(true)
	})
	b.e.SetStartGraceForTest(200 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
	runs, _ := b.s.RunsByTicket(1)
	for _, m := range waitMeasures(t, b.s, runs[0].ID, 2) {
		if m.Weight == nil || (*m.Weight != 9 && *m.Weight != 8) {
			t.Errorf("mesure : %+v", m)
		}
	}
}

// Critère 3 : une commande démarrée normalement garde ses points au-delà du délai de démarrage.
func TestStartedCommandKeepsPoints(t *testing.T) {
	t.Parallel()
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		c := h.run("sleep 1 #w3")
		if c == nil {
			return
		}
		defer c.Wait()
		time.Sleep(600 * time.Millisecond)
		if s := b.e.SchedForTest(); len(s.Running) != 1 || s.Used != 3 {
			t.Errorf("état : %+v", s)
		}
		played.Store(true)
	})
	b.e.SetStartGraceForTest(200 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}

// hookTimeout est hook pour un appel Bash avec un « timeout ».
func (h hooker) hookTimeout(command string, timeout time.Duration) string {
	in, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": command, "timeout": timeout.Milliseconds()}})
	var out bytes.Buffer
	measure.Hook(bytes.NewReader(in), &out, h.sock, []string{"NEWTON_RUN=" + h.mark}, h.self)
	return updatedCommand(h.t, out.Bytes())
}

// launch démarre la commande réécrite ; done est fermé à la fin de son shell.
func launch(t *testing.T, upd string) (c *exec.Cmd, done chan struct{}) {
	t.Helper()
	c, done = exec.Command("sh", "-c", upd), make(chan struct{})
	if err := c.Start(); err != nil {
		t.Error(err)
	}
	go func() { c.Wait(); close(done) }()
	t.Cleanup(func() { c.Process.Kill() })
	return c, done
}

func ended(done chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// Critères 6, 7, 8, 10 : à la fin du délai de l'appel, la commande rend ses points sans être arrêtée, la file avance,
// et la mesure reste complète et unique.
func TestBashTimeoutReturnsPoints(t *testing.T) {
	t.Parallel()
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		upd := h.hookTimeout("sleep 1.5 #w7", 400*time.Millisecond)
		if upd == "" {
			return
		}
		began := time.Now()
		_, done := launch(t, upd)
		next := h.hook("true #w5") // 7 + 5 = 12 : attend
		if next == "" {
			return
		}
		if d := time.Since(began); d < 350*time.Millisecond || d > 1400*time.Millisecond || ended(done) {
			t.Errorf("passée après %s, commande lente finie : %v", d, ended(done))
		}
		s := b.e.SchedForTest()
		if s.Used != 5 || len(s.Running) != 1 || s.Running[0].Weight != 5 {
			t.Errorf("état : %+v", s)
		}
		runShell(t, next)
		<-done
		waitFor(t, "points rendus", func() bool { return b.e.SchedForTest().Used == 0 })
		played.Store(true)
	})
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
	runs, _ := b.s.RunsByTicket(1)
	ms := waitMeasures(t, b.s, runs[0].ID, 2)
	time.Sleep(200 * time.Millisecond)
	if ms, _ = b.s.MeasuresByRun(runs[0].ID); len(ms) != 2 {
		t.Fatalf("mesures : %+v", ms)
	}
	for _, m := range ms {
		if *m.Weight == 7 && (m.DurationMS < 1400 || m.WaitMS == nil) {
			t.Errorf("mesure de la commande passée en arrière-plan : %+v", m)
		}
	}
}

// Critères 6, 9 : le délai est compté depuis le démarrage (l'attente dans la file n'en fait pas partie), et une
// commande au délai plus long garde ses points quand une autre les a rendus.
func TestBashTimeoutCountsFromStart(t *testing.T) {
	t.Parallel()
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		first := h.run("sleep 1 #w9")
		if first == nil {
			return
		}
		queued := h.hookTimeout("sleep 3 #w4", 600*time.Millisecond) // attend la fin de la première, environ 1 s
		first.Wait()
		if queued == "" {
			return
		}
		long := h.hookTimeout("sleep 3 #w3", 600*time.Second)
		if long == "" {
			return
		}
		_, d1 := launch(t, queued)
		_, d2 := launch(t, long)
		time.Sleep(250 * time.Millisecond)
		if s := b.e.SchedForTest(); len(s.Running) != 2 || s.Used != 7 {
			t.Errorf("délai pas encore écoulé : %+v", s)
		}
		time.Sleep(900 * time.Millisecond)
		if s := b.e.SchedForTest(); len(s.Running) != 1 || s.Running[0].Weight != 3 || s.Used != 3 || ended(d1) {
			t.Errorf("après le délai court : %+v", s)
		}
		<-d1
		<-d2
		played.Store(true)
	})
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}

// Critère 8 avec le plafond : la mesure attend le groupe vide et porte le pic de RAM et le CPU.
func TestQuotaBashTimeoutMeasure(t *testing.T) {
	t.Parallel()
	var q *qbench
	var once, played atomic.Bool
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		upd := h.hookTimeout("sleep 1.2 #w7", 300*time.Millisecond)
		if upd == "" {
			return
		}
		tok := tokenOf(t, upd)
		q.holdGroup(sliceOf(sp), tok, true, map[string]string{"memory.peak": "123456\n", "cpu.stat": "usage_usec 2500000\n"})
		_, done := launch(t, upd)
		waitFor(t, "points rendus au délai", func() bool { return q.e.SchedForTest().Used == 0 })
		if ended(done) {
			t.Error("la commande est déjà finie")
		}
		<-done
		runs, _ := q.s.RunsByTicket(1)
		if ms, _ := q.s.MeasuresByRun(runs[0].ID); len(ms) != 0 {
			t.Errorf("mesure écrite avant le groupe vide : %+v", ms)
		}
		q.holdGroup(sliceOf(sp), tok, false, nil)
		waitMeasures(t, q.s, runs[0].ID, 1)
		if s := q.e.SchedForTest(); s.Used != 0 || len(s.Running) != 0 {
			t.Errorf("total après la fin : %+v", s)
		}
		played.Store(true)
	})
	q.ticket(t, "feature", "A")
	q.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
	runs, _ := q.s.RunsByTicket(1)
	m := waitMeasures(t, q.s, runs[0].ID, 1)[0]
	if m.PeakBytes == nil || *m.PeakBytes != 123456 || m.CPUMS == nil || *m.CPUMS != 2500 || *m.Weight != 7 || m.WaitMS == nil || m.DurationMS < 1100 {
		t.Errorf("mesure : %+v", m)
	}
}

// realWeigh pèse comme Newton (commandes sans poids comprises) avec le poids « #wN » des commandes pesées. A lone
// « sleep » stands here for a slow command: it keeps its imposed weight, although Newton gives it none.
func realWeigh(command string, ticketID int64) int {
	if _, ok := actweight.Normalize(command, ""); !ok && actweight.SleepUse(command) != actweight.SleepAlone {
		return 0
	}
	return weightOf(command, ticketID)
}

// waitSleeping waits until the shell of a launched command runs its sleep, so that Newton has received its start:
// a shell killed before that keeps its points until startGrace. The shell may or may not exec its last command.
func waitSleeping(t *testing.T, c *exec.Cmd) {
	t.Helper()
	waitFor(t, "commande démarrée", func() bool {
		pid := strconv.Itoa(c.Process.Pid)
		kids, _ := os.ReadFile("/proc/" + pid + "/task/" + pid + "/children")
		for _, p := range append(strings.Fields(string(kids)), pid) {
			if comm, _ := os.ReadFile("/proc/" + p + "/comm"); string(comm) == "sleep\n" {
				return true
			}
		}
		return false
	})
}

// Critères 11, 12, 18 : file pleine à cause d'une commande lente, son agent l'arrête, avant comme après son passage en
// arrière-plan.
func TestAgentStopsItsSlowCommandWithFullQueue(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		timeout time.Duration
	}{{"avant le délai", 600 * time.Second}, {"après le passage en arrière-plan", 300 * time.Millisecond}} {
		t.Run(c.name, func(t *testing.T) {
			var played atomic.Bool
			b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
				upd := h.hookTimeout("sleep 30 #w9", c.timeout) // 1 point libre : file pleine
				if upd == "" {
					return
				}
				slow, done := launch(t, upd)
				background := c.timeout < time.Second
				var second *exec.Cmd
				if background {
					waitFor(t, "arrière-plan", func() bool { return len(b.e.SchedForTest().Running) == 0 })
					other := h.hook("sleep 30 #w9") // la file est de nouveau pleine
					if other == "" {
						return
					}
					second, _ = launch(t, other)
				}
				waiting := make(chan string, 1)
				go func() { waiting <- h.hook("sleep 0.1 #w5") }()
				waitFor(t, "file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })

				waitSleeping(t, slow)
				asked := time.Now()
				stop := h.hook(fmt.Sprintf("kill %d", slow.Process.Pid))
				if stop == "" || time.Since(asked) > 2*time.Second || len(b.e.SchedForTest().Queue) != 1 || ended(done) {
					t.Errorf("arrêt %q après %s", stop, time.Since(asked))
					return
				}
				runShell(t, stop)
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("la commande lente n'est pas arrêtée")
					return
				}
				if background { // la seconde commande lente tient toujours les points : arrêtée de même
					waitSleeping(t, second)
					runShell(t, h.hook(fmt.Sprintf("pkill -x nwt-absent || kill %d", second.Process.Pid)))
				}
				select {
				case next := <-waiting:
					if next == "" {
						t.Error("la commande en file n'a pas de jeton")
						return
					}
					runShell(t, next)
				case <-time.After(5 * time.Second):
					t.Error("la file n'avance pas")
					return
				}
				played.Store(true)
			})
			b.e.SetWeighForTest(realWeigh)
			b.ticket(t, "feature", "A")
			b.drain()
			if !played.Load() {
				t.Fatal("scénario non joué")
			}
		})
	}
}

// Critères 14, 16 : la file qui n'avance plus est signalée après le seuil, et plus dès qu'une commande pesée passe.
func TestStalledQueue(t *testing.T) {
	t.Parallel()
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		slow := h.run("sleep 1.5 #w7")
		if slow == nil {
			return
		}
		time.Sleep(600 * time.Millisecond)
		// File vide : rien à signaler, même sans passage depuis longtemps.
		if s := b.e.SchedForTest(); s.Stalled != 0 {
			t.Errorf("file vide : %+v", s)
		}
		waiting := make(chan string, 1)
		go func() { waiting <- h.hook("true #w5") }()
		waitFor(t, "file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
		before := b.e.SchedForTest()
		if before.Stalled != 0 { // le compte part du moment où la file cesse d'être vide
			t.Errorf("avant le seuil : %+v", before)
		}
		h.hook("ls") // sans poids : ne remet pas le compte à zéro
		time.Sleep(500 * time.Millisecond)
		stalled := b.e.SchedForTest()
		if stalled.Stalled < 400*time.Millisecond || stalled.Version <= before.Version {
			t.Errorf("bloquée : %+v", stalled)
		}
		if again := b.e.SchedForTest(); again.Version != stalled.Version {
			t.Errorf("la version change à chaque lecture : %d puis %d", stalled.Version, again.Version)
		}
		slow.Wait()
		next := <-waiting
		s := b.e.SchedForTest()
		if next == "" || s.Stalled != 0 || s.Version <= stalled.Version {
			t.Errorf("après le passage : %+v", s)
		}
		runShell(t, next)
		played.Store(true)
	})
	b.e.SetStallAfterForTest(400 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}
