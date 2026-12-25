package engine_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"newton/internal/runner"
)

// The bench has 16 GB and 8 cores, the default share is half of them: 8 GB of RAM and 4 cores.
const gib = 1 << 30

// rest is one command of a bench with a cap whose shell has ended while its group stays populated.
type rest struct {
	q          *qbench
	slice, tok string
}

// leave runs a command of the given weight to the end of its shell and leaves processes in its group.
func (q *qbench) leave(t *testing.T, h hooker, slice, command string) rest {
	t.Helper()
	upd := h.hook(command)
	if upd == "" {
		t.Error("pas de jeton :", command)
		return rest{}
	}
	r := rest{q: q, slice: slice, tok: tokenOf(t, upd)}
	r.hold(true, 0, 0)
	runShell(t, upd)
	return r
}

// hold writes what the processes of the group use: the CPU time used so far and the RAM held now.
func (r rest) hold(populated bool, cpu time.Duration, ram int64) {
	r.q.holdGroup(r.slice, r.tok, populated, map[string]string{
		"cpu.stat": fmt.Sprintf("usage_usec %d\n", cpu.Microseconds()), "memory.current": fmt.Sprintf("%d\n", ram)})
}

func (q *qbench) waitUsed(t *testing.T, what string, points int) {
	t.Helper()
	waitFor(t, what, func() bool { return q.e.SchedForTest().Used == points })
}

// withRest runs script as the only played agent of a bench with a cap and a shortened reading interval.
func withRest(t *testing.T, script func(q *qbench, sp runner.Spec, h hooker)) *qbench {
	t.Helper()
	var once, played atomic.Bool
	var q *qbench
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if !once.Swap(true) {
			script(q, sp, h)
			played.Store(true)
		}
	})
	q.e.SetRestPollForTest(100 * time.Millisecond)
	q.ticket(t, "feature", "A")
	q.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
	return q
}

// An idle server holds nothing; when it works its points go up, then down again. The measure is unique, written once
// the group is empty, with the weight of the command.
func TestRestPointsFollowUse(t *testing.T) {
	t.Parallel()
	q := withRest(t, func(q *qbench, sp runner.Spec, h hooker) {
		r := q.leave(t, h, sliceOf(sp), "true #w3")
		q.waitUsed(t, "serveur inactif", 0)
		runs, _ := q.s.RunsByTicket(1)
		if s := q.e.SchedForTest(); len(s.Running) != 0 {
			t.Errorf("serveur inactif listé : %+v", s)
		}

		// RAM : 2 Go sur 8 = 25 %.
		r.hold(true, 0, 2*gib)
		q.waitUsed(t, "RAM qui monte", 3)
		s := q.e.SchedForTest()
		if len(s.Running) != 1 || !s.Running[0].Rest || s.Running[0].Weight != 3 || s.Running[0].TicketID != 1 || s.Running[0].Command != "true #w3" {
			t.Errorf("reste : %+v", s.Running)
		}

		// CPU : bien plus que les 4 cœurs de la part entre deux relevés.
		stop := make(chan struct{})
		busy := make(chan struct{})
		go func() {
			defer close(busy)
			for cpu := time.Duration(0); ; cpu += 10 * time.Second {
				r.hold(true, cpu, 0)
				select {
				case <-stop:
					r.hold(true, cpu, 0)
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
		}()
		q.waitUsed(t, "CPU qui monte", 5)
		close(stop)
		<-busy
		q.waitUsed(t, "serveur calmé", 0)

		r.hold(true, 0, gib)
		q.waitUsed(t, "RAM à 12 %", 2)
		if ms, _ := q.s.MeasuresByRun(runs[0].ID); len(ms) != 0 {
			t.Errorf("mesure écrite avant le groupe vide : %+v", ms)
		}
		r.hold(false, 0, 0)
		q.waitUsed(t, "groupe vide", 0)
		waitMeasures(t, q.s, runs[0].ID, 1)
	})
	runs, _ := q.s.RunsByTicket(1)
	ms, _ := q.s.MeasuresByRun(runs[0].ID)
	if len(ms) != 1 || ms[0].Weight == nil || *ms[0].Weight != 3 {
		t.Fatalf("mesures : %+v", ms)
	}
}

// Until the first reading, the command keeps its points: tests started with « & » open no gap.
func TestRestKeepsPointsUntilFirstReading(t *testing.T) {
	t.Parallel()
	var once, played atomic.Bool
	var q *qbench
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		r := q.leave(t, h, sliceOf(sp), "true #w7")
		time.Sleep(500 * time.Millisecond)
		if s := q.e.SchedForTest(); s.Used != 7 || len(s.Running) != 1 || !s.Running[0].Rest {
			t.Errorf("avant le premier relevé : %+v", s)
		}
		r.hold(false, 0, 0)
		q.waitUsed(t, "groupe vide", 0)
		played.Store(true)
	})
	q.e.SetRestPollForTest(time.Hour)
	q.ticket(t, "feature", "A")
	q.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}

// A command without weight leaves a server too: it is counted the same way.
func TestRestOfAnUnweighedCommand(t *testing.T) {
	t.Parallel()
	withRest(t, func(q *qbench, sp runner.Spec, h hooker) {
		r := q.leave(t, h, sliceOf(sp), "true")
		if u := q.e.SchedForTest().Used; u != 0 {
			t.Error("points avant le relevé :", u)
		}
		r.hold(true, 0, 2*gib)
		q.waitUsed(t, "serveur sans poids compté", 3)
		r.hold(false, 0, 0)
		q.waitUsed(t, "groupe vide", 0)
	})
}

// What is left behind may go over the capacity: nothing is stopped, the next command waits for the points.
func TestRestsOverCapacityStopNothing(t *testing.T) {
	t.Parallel()
	withRest(t, func(q *qbench, sp runner.Spec, h hooker) {
		var rests []rest
		for range 3 {
			rests = append(rests, q.leave(t, h, sliceOf(sp), "true"))
		}
		upd := h.hook("sleep 0.6 #w1")
		if upd == "" {
			return
		}
		running := rest{q: q, slice: sliceOf(sp), tok: tokenOf(t, upd)}
		running.hold(true, 0, 0)
		_, done := launch(t, upd)
		for _, r := range rests {
			r.hold(true, 0, 5*gib) // 62 % : 5 points chacun
		}
		q.waitUsed(t, "dépassement", 16)
		if s := q.e.SchedForTest(); !s.Over || len(s.Running) != 4 {
			t.Errorf("état : %+v", s)
		}
		waiting := make(chan string, 1)
		go func() { waiting <- h.hook("true #w5") }()
		waitFor(t, "file", func() bool { return len(q.e.SchedForTest().Queue) == 1 })
		rests[0].hold(false, 0, 0)
		rests[1].hold(false, 0, 0)
		q.waitUsed(t, "deux restes finis", 6)
		<-done
		running.hold(false, 0, 0)
		select {
		case upd := <-waiting:
			if upd == "" {
				t.Error("pas de jeton")
			}
		case <-time.After(5 * time.Second):
			t.Error("la commande en file n'a pas passé")
		}
		rests[2].hold(false, 0, 0)
	})
}

// The end of the run gives the points of what it left behind back.
func TestRestPointsReturnedAtEndOfRun(t *testing.T) {
	t.Parallel()
	q := withRest(t, func(q *qbench, sp runner.Spec, h hooker) {
		r := q.leave(t, h, sliceOf(sp), "true")
		r.hold(true, 0, 5*gib)
		q.waitUsed(t, "reste compté", 5)
	})
	if s := q.e.SchedForTest(); s.Used != 0 || len(s.Running) != 0 {
		t.Fatalf("après l'exécution : %+v", s)
	}
}

// Without a cap nothing can be read: what is left behind holds no points and nothing fails.
func TestRestWithoutCapHoldsNothing(t *testing.T) {
	t.Parallel()
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		upd := h.hook("timeout 1 tail -f /dev/null </dev/null >/dev/null 2>&1 & true #w7")
		if upd == "" {
			return
		}
		runShell(t, upd)
		waitFor(t, "points rendus", func() bool { s := b.e.SchedForTest(); return s.Used == 0 && len(s.Running) == 0 })
		played.Store(true)
	})
	b.e.SetRestPollForTest(100 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}

// What is left behind never blocks the queue by itself: with no foreground command holding points, the first command
// passes, one at a time.
func TestRestsNeverBlockTheQueue(t *testing.T) {
	t.Parallel()
	withRest(t, func(q *qbench, sp runner.Spec, h hooker) {
		slice := sliceOf(sp)
		rests := []rest{q.leave(t, h, slice, "true"), q.leave(t, h, slice, "true")}
		for _, r := range rests {
			r.hold(true, 0, 5*gib)
		}
		q.waitUsed(t, "restes à 10 points", 10)

		passed := make(chan string, 2)
		go func() { passed <- h.hook("true #w5") }()
		var first string
		select {
		case first = <-passed:
		case <-time.After(5 * time.Second):
			t.Error("la première commande n'a pas passé")
		}
		if first == "" {
			return
		}
		running := rest{q: q, slice: slice, tok: tokenOf(t, first)}
		running.hold(true, 0, 0)
		go func() { passed <- h.hook("true #w4") }()
		waitFor(t, "file", func() bool { return len(q.e.SchedForTest().Queue) == 1 })
		time.Sleep(300 * time.Millisecond)
		if s := q.e.SchedForTest(); len(s.Queue) != 1 || s.Used != 15 {
			t.Errorf("une seule à la fois : %+v", s)
		}
		running.hold(false, 0, 0)
		runShell(t, first)
		select {
		case upd := <-passed:
			if upd == "" {
				t.Error("pas de jeton")
			}
		case <-time.After(5 * time.Second):
			t.Error("la seconde commande n'a pas passé")
		}
		for _, r := range rests {
			r.hold(false, 0, 0)
		}
	})
}

// A command that becomes a rest no longer holds back the queue, even before any reading.
func TestQueueExaminedWhenACommandBecomesARest(t *testing.T) {
	t.Parallel()
	var once, played atomic.Bool
	var q *qbench
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		upd := h.hook("true #w7")
		if upd == "" {
			return
		}
		r := rest{q: q, slice: sliceOf(sp), tok: tokenOf(t, upd)}
		r.hold(true, 0, 0)
		passed := make(chan string, 1)
		go func() { passed <- h.hook("true #w5") }()
		waitFor(t, "file", func() bool { return len(q.e.SchedForTest().Queue) == 1 })
		runShell(t, upd)
		select {
		case next := <-passed:
			if next == "" {
				t.Error("pas de jeton")
			}
		case <-time.After(5 * time.Second):
			t.Error("la commande en file n'a pas passé")
		}
		r.hold(false, 0, 0)
		played.Store(true)
	})
	q.e.SetRestPollForTest(time.Hour)
	q.ticket(t, "feature", "A")
	q.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}
