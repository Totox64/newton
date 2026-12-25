package engine_test

import (
	"context"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newton/internal/runner"
	"newton/internal/store"
)

// Shortened thresholds: warning after 600 ms, a command counts from 200 ms.
const (
	idleAfterTest = 600 * time.Millisecond
	idleMinTest   = 200 * time.Millisecond
	idlePollTest  = 20 * time.Millisecond
)

const noCPU, someCPU = "usage_usec 5000\n", "usage_usec 1000000\n"

// idleCommand is a command started by the scripted agent in its fake cgroup.
type idleCommand struct {
	c    *exec.Cmd
	done chan struct{}
	end  func() // waits for the shell, then empties the group
}

// start runs upd, rewritten by the hook, with cpu as the content of cpu.stat ("" : no such file).
func (q *qbench) start(t *testing.T, slice, upd, cpu string) idleCommand {
	t.Helper()
	tok := tokenOf(t, upd)
	files := map[string]string{}
	if cpu != "" {
		files["cpu.stat"] = cpu
	}
	q.holdGroup(slice, tok, true, files)
	c, done := launch(t, upd)
	return idleCommand{c: c, done: done, end: func() {
		<-done
		q.holdGroup(slice, tok, false, nil)
	}}
}

// idleScene plays script once, in the first run of a ticket, or of the Éclaireur when scout is set.
func idleScene(t *testing.T, scout bool, poll time.Duration, script func(q *qbench, sp runner.Spec, h hooker)) *qbench {
	t.Helper()
	var q *qbench
	var once, played atomic.Bool
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		script(q, sp, h)
		played.Store(true)
	})
	q.e.SetIdleForTest(idleAfterTest, idleMinTest, poll)
	if scout {
		q.sheetless()
		q.e.Tick(context.Background())
		q.e.Wait()
	} else {
		q.ticket(t, "feature", "A")
		q.drain()
	}
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
	return q
}

func idleEvents(t *testing.T, s *store.Store) []store.Event {
	t.Helper()
	evs, err := s.Events()
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Event
	for _, e := range evs {
		if e.Kind == store.EventAttenteInactive {
			out = append(out, e)
		}
	}
	return out
}

// The profile of the failed runs: idle commands in a row, then in parallel. The run is reported while the current
// command is still running, once, and nothing is stopped.
func TestIdleWaitReportedDuringRun(t *testing.T) {
	// Not parallel: the result depends on short real delays.
	q := idleScene(t, false, idlePollTest, func(q *qbench, sp runner.Spec, h hooker) {
		first := q.start(t, sliceOf(sp), h.hook("sleep 0.4"), noCPU)
		first.end()
		if len(q.e.SchedForTest().Idle) != 0 {
			t.Error("signalée avant le seuil")
		}
		version := q.e.SchedForTest().Version
		var group []idleCommand
		for range 3 {
			group = append(group, q.start(t, sliceOf(sp), h.hook("sleep 1.5 #w1"), noCPU))
		}
		waitFor(t, "attente signalée", func() bool { return len(idleEvents(t, q.s)) == 1 })
		for _, c := range group {
			if ended(c.done) {
				t.Error("signalée après la fin de la commande")
			}
		}
		st := q.e.SchedForTest()
		if len(st.Idle) != 1 || st.Idle[0].TicketID != 1 || !st.Idle[0].Ongoing || st.Idle[0].For < idleAfterTest || st.Version == version {
			t.Errorf("état : %+v", st)
		}
		if tk, _ := q.s.Ticket(1); tk.State != "running" || tk.Paused {
			t.Errorf("ticket modifié : %+v", tk)
		}
		for _, c := range group {
			c.end()
			if !c.c.ProcessState.Success() {
				t.Error("commande arrêtée :", c.c.ProcessState)
			}
		}
		// Parallel commands count once: 0.4 s then 1.5 s, not 0.4 s then 4.5 s.
		if d := q.e.SchedForTest().Idle[0].For; d > 2500*time.Millisecond {
			t.Error("commandes simultanées comptées plusieurs fois :", d)
		}

		// Activity: the wait is over, the run stays listed until it ends.
		active := q.start(t, sliceOf(sp), h.hook("sleep 0.3"), someCPU)
		waitFor(t, "reprise", func() bool { s := q.e.SchedForTest(); return len(s.Idle) == 1 && !s.Idle[0].Ongoing })
		active.end()
		if d := q.e.SchedForTest().Idle[0].For; d < idleAfterTest {
			t.Error("plus longue attente perdue :", d)
		}
		// A second episode is shown but not logged again.
		again := q.start(t, sliceOf(sp), h.hook("sleep 1"), noCPU)
		waitFor(t, "seconde attente", func() bool { return q.e.SchedForTest().Idle[0].Ongoing })
		again.end()
	})
	evs := idleEvents(t, q.s)
	runs, _ := q.s.RunsByTicket(1)
	if len(evs) != 1 || evs[0].RunID != runs[0].ID || evs[0].TicketID != 1 || evs[0].ProjectID == 0 {
		t.Fatalf("événements : %+v", evs)
	}
	if m := evs[0].Message; !strings.HasPrefix(m, "L'agent attend depuis ") || !strings.HasSuffix(m, " sans activité") || strings.Contains(m, "sleep") {
		t.Errorf("message : %q", m)
	}
	if s := q.e.SchedForTest(); len(s.Idle) != 0 {
		t.Errorf("après l'exécution : %+v", s.Idle)
	}
}

// A run without a ticket is only logged, without a ticket.
func TestIdleWaitOfProjectRun(t *testing.T) {
	// Not parallel: the result depends on short real delays.
	q := idleScene(t, true, idlePollTest, func(q *qbench, sp runner.Spec, h hooker) {
		c := q.start(t, sliceOf(sp), h.hook("sleep 1"), noCPU)
		waitFor(t, "attente signalée", func() bool { return len(idleEvents(t, q.s)) == 1 })
		if s := q.e.SchedForTest(); len(s.Idle) != 1 || s.Idle[0].TicketID != 0 {
			t.Errorf("état : %+v", s.Idle)
		}
		c.end()
	})
	if evs := idleEvents(t, q.s); len(evs) != 1 || evs[0].TicketID != 0 || evs[0].RunID == 0 {
		t.Fatalf("%+v", evs)
	}
}

func TestIdleWaitNotReported(t *testing.T) {
	// Not parallel: the result depends on short real delays.
	// quiet lets the reading loop see the final state before checking that nothing was reported.
	quiet := func(t *testing.T, q *qbench) {
		time.Sleep(5 * idlePollTest)
		if s, evs := q.e.SchedForTest(), idleEvents(t, q.s); len(s.Idle) != 0 || len(evs) != 0 {
			t.Errorf("signalée à tort : %+v %+v", s.Idle, evs)
		}
	}
	long := func(t *testing.T, q *qbench, sp runner.Spec, upd, cpu string) {
		c := q.start(t, sliceOf(sp), upd, cpu)
		time.Sleep(idleAfterTest + 300*time.Millisecond)
		quiet(t, q)
		c.end()
	}
	for name, script := range map[string]func(*testing.T, *qbench, runner.Spec, hooker){
		"commande active": func(t *testing.T, q *qbench, sp runner.Spec, h hooker) {
			long(t, q, sp, h.hook("sleep 1.2"), someCPU)
		},
		"cpu.stat absent": func(t *testing.T, q *qbench, sp runner.Spec, h hooker) {
			long(t, q, sp, h.hook("sleep 1.2"), "")
		},
		"serveur derrière un shell terminé": func(t *testing.T, q *qbench, sp runner.Spec, h hooker) {
			upd := h.hook("true")
			c := q.start(t, sliceOf(sp), upd, noCPU)
			<-c.done // the group stays populated
			time.Sleep(idleAfterTest + 300*time.Millisecond)
			quiet(t, q)
			c.end()
		},
		"attente dans la file, commande inactive en parallèle": func(t *testing.T, q *qbench, sp runner.Spec, h hooker) {
			first := q.start(t, sliceOf(sp), h.hook("sleep 1.5 #w8"), noCPU)
			queued := make(chan string)
			go func() { queued <- h.hook("true #w5") }() // 8 + 5 > 10
			time.Sleep(idleAfterTest + 300*time.Millisecond)
			quiet(t, q)
			first.end()
			q.start(t, sliceOf(sp), <-queued, noCPU).end()
			quiet(t, q)
		},
	} {
		t.Run(name, func(t *testing.T) {
			idleScene(t, false, idlePollTest, func(q *qbench, sp runner.Spec, h hooker) { script(t, q, sp, h) })
		})
	}

	// An active command finished between two readings still resets the count: its CPU is read at the end of its shell.
	t.Run("commande active entre deux lectures", func(t *testing.T) {
		idleScene(t, false, 700*time.Millisecond, func(q *qbench, sp runner.Spec, h hooker) {
			q.start(t, sliceOf(sp), h.hook("sleep 0.4"), noCPU).end()
			q.start(t, sliceOf(sp), h.hook("true"), someCPU).end()
			q.start(t, sliceOf(sp), h.hook("sleep 0.4"), noCPU).end()
			time.Sleep(1500 * time.Millisecond)
			quiet(t, q)
		})
	})

	// Without a cap there is no group, hence no CPU reading and no warning.
	t.Run("sans plafond", func(t *testing.T) {
		var played atomic.Bool
		b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
			c := h.run("sleep 1.2")
			if c == nil {
				return
			}
			c.Wait()
			if s, evs := b.e.SchedForTest(), idleEvents(t, b.s); len(s.Idle) != 0 || len(evs) != 0 {
				t.Errorf("signalée à tort : %+v %+v", s.Idle, evs)
			}
			played.Store(true)
		})
		b.e.SetIdleForTest(idleAfterTest, idleMinTest, idlePollTest)
		b.ticket(t, "feature", "A")
		b.drain()
		if !played.Load() {
			t.Fatal("scénario non joué")
		}
	})
}

// The agent still waits for a command past the timeout of its Bash call: its idle wait is reported, weighed or not.
func TestIdleWaitPastBashTimeout(t *testing.T) {
	// Not parallel: the result depends on short real delays.
	for name, command := range map[string]string{"non pesée": "sleep 1.2", "pesée": "sleep 1.2 #w3"} {
		t.Run(name, func(t *testing.T) {
			idleScene(t, false, idlePollTest, func(q *qbench, sp runner.Spec, h hooker) {
				c := q.start(t, sliceOf(sp), h.hookTimeout(command, 300*time.Millisecond), noCPU)
				waitFor(t, "attente signalée", func() bool { return len(idleEvents(t, q.s)) == 1 })
				if ended(c.done) {
					t.Error("signalée après la fin de la commande")
				}
				c.end()
			})
		})
	}
}
