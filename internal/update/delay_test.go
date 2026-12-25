package update_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/update"
)

const defaultDelay = store.DefaultSuspendDelay * time.Hour

// restart replaces the pilot and the engine, as a restart of Newton does.
func restart(b *pilotBench, c *clock) {
	b.t.Helper()
	b.e = &fakeEngine{}
	b.p = b.pilot("")
	b.p.Now = func() time.Time { return c.t }
	b.p.Record()
}

// launcher plays the launcher once the pilot has asked for the switch: it leaves the result, then Newton restarts.
func launcher(b *pilotBench, c *clock, ok bool) {
	b.t.Helper()
	p := b.pending()
	if p == nil {
		b.t.Fatal("aucune bascule en attente")
	}
	r := &store.Update{Attempt: p.Attempt, Commit: p.Commit, From: p.From, OK: ok, At: c.t}
	if !ok {
		r.Stage, r.RolledBack = store.StageControle, true
	}
	if err := b.d.SaveState(update.State{Result: r}); err != nil {
		b.t.Fatal(err)
	}
	restart(b, c)
}

// again makes a newer version wait for a calm moment behind a running agent.
func again(b *pilotBench, newer string) {
	b.t.Helper()
	b.newer, b.builds, b.buildErr, b.during = newer, nil, nil, nil
	b.e.set(engine.Activity{Agents: 1})
	b.p.CheckNow(context.Background())
}

// updated returns a bench whose last automatic update succeeded at the returned time.
func updated(t *testing.T) (*pilotBench, *clock, time.Time) {
	t.Helper()
	b, c := waiting(t)
	b.auto()
	b.step()
	b.e.set(engine.Activity{})
	b.step()
	at := c.t
	launcher(b, c, true)
	return b, c, at
}

// suspendsAt checks that the suspension starts exactly at want.
func suspendsAt(t *testing.T, b *pilotBench, c *clock, want time.Time) {
	t.Helper()
	c.t = want.Add(-time.Second)
	if st := b.step(); st.Suspended || b.e.isHeld() {
		t.Fatalf("suspendu avant %v : %+v", want, st)
	}
	c.t = want
	if st := b.step(); !st.Suspended || !b.e.isHeld() {
		t.Fatalf("pas suspendu à %v : %+v", want, st)
	}
}

func TestDelayHoldsBackTheSuspension(t *testing.T) {
	b, c, at := updated(t)
	again(b, "ccc")
	c.advance(time.Hour)
	b.step()
	c.advance(update.SuspendAfter + time.Minute)
	if st := b.step(); st.Suspended || len(b.e.holds) != 0 || st.Phase != update.PhaseWaiting {
		t.Fatalf("%+v", st)
	}
	suspendsAt(t, b, c, at.Add(defaultDelay))
}

func TestDelayEndingSoonKeepsTheTenMinutes(t *testing.T) {
	b, c, at := updated(t)
	c.t = at.Add(defaultDelay - 5*time.Minute)
	again(b, "ccc")
	since := c.t
	b.step()
	suspendsAt(t, b, c, since.Add(update.SuspendAfter))
}

func TestDelaySurvivesRestarts(t *testing.T) {
	b, c, at := updated(t)
	c.advance(time.Hour)
	restart(b, c)
	again(b, "ccc")
	b.step()
	suspendsAt(t, b, c, at.Add(defaultDelay))
}

func TestFailedOrPostponedUpdateStartsNoDelay(t *testing.T) {
	for name, fail := range map[string]func(*pilotBench, *clock){
		"construction": func(b *pilotBench, c *clock) {
			b.buildErr = update.BuildError{Output: "x"}
			b.e.set(engine.Activity{})
			b.step()
		},
		"retour arrière": func(b *pilotBench, c *clock) {
			b.e.set(engine.Activity{})
			b.step()
			launcher(b, c, false)
		},
		"report": func(b *pilotBench, c *clock) {
			b.buildErr = update.Postponed{Reason: "Dépôt distant injoignable.", Err: errors.New("x")}
			b.e.set(engine.Activity{})
			b.step()
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, c := waiting(t)
			b.auto()
			b.step()
			fail(b, c)
			again(b, "ccc")
			since := c.t
			b.step()
			suspendsAt(t, b, c, since.Add(update.SuspendAfter))
		})
	}
}

// An update asked for by the button, or forced despite its CI, neither starts nor moves a delay.
func TestRequestedUpdateLeavesTheDelayAlone(t *testing.T) {
	ask := map[string]func(*ciBench){
		"demandée": func(b *ciBench) {
			b.main("c:pass")
			b.p.CheckNow(context.Background())
			b.request()
		},
		"forcée": func(b *ciBench) {
			b.main("c:fail")
			b.p.CheckNow(context.Background())
			b.force("c")
		},
	}
	for name, how := range ask {
		for _, running := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				b := newCI(t)
				b.auto()
				c, ci := b.clock, b.p.CI
				reboot := func() {
					restart(b.pilotBench, c)
					b.p.CI = ci
				}
				var first time.Time
				if running {
					b.main("b:pass")
					b.pass()
					first = c.t
					p := b.pending()
					b.d.SaveState(update.State{Result: &store.Update{Attempt: p.Attempt, Commit: "b", From: "aaa", OK: true, At: c.t}})
					reboot()
					c.advance(time.Hour)
				}
				b.builds = nil
				how(b)
				b.installed(b.step(), "c")
				p := b.pending()
				b.d.SaveState(update.State{Result: &store.Update{Attempt: p.Attempt, Commit: "c", From: "b", OK: true, At: c.t}})
				reboot()
				b.e.set(engine.Activity{Agents: 1})
				b.main("d:pass")
				b.p.CheckNow(context.Background())
				since := c.t
				b.step()
				want := since.Add(update.SuspendAfter)
				if running {
					want = first.Add(defaultDelay)
				}
				suspendsAt(t, b.pilotBench, c, want)
			})
		}
	}
}

func TestCalmDuringTheDelayInstallsTheNewestAtOnce(t *testing.T) {
	b, c, _ := updated(t)
	again(b, "ccc")
	b.step()
	c.advance(time.Hour)
	b.newer = "ddd"
	b.pass()
	b.e.set(engine.Activity{})
	if st := b.step(); st.Phase != update.PhaseStopping || st.Target != "ddd" || !slices.Equal(b.builds, []string{"ddd"}) ||
		len(b.e.holds) != 0 {
		t.Fatalf("%+v %v %v", st, b.builds, b.e.holds)
	}
}

func TestRequestDuringTheDelaySuspendsAfterTenMinutes(t *testing.T) {
	b, c, _ := updated(t)
	again(b, "ccc")
	if err := b.p.Request(); err != nil {
		t.Fatal(err)
	}
	since := c.t
	b.step()
	suspendsAt(t, b, c, since.Add(update.SuspendAfter))
}

func TestDelaySettingAppliesAtOnce(t *testing.T) {
	for _, hours := range []int{0, 1} {
		b, c, _ := updated(t)
		again(b, "ccc")
		b.step()
		c.advance(time.Hour)
		if st := b.step(); st.Suspended {
			t.Fatal(hours, "suspendu trop tôt")
		}
		if err := b.s.SetSuspendDelay(hours); err != nil {
			t.Fatal(err)
		}
		if st := b.step(); !st.Suspended || !b.e.isHeld() {
			t.Fatalf("%d : %+v", hours, st)
		}
	}
}

func TestSuspendFrom(t *testing.T) {
	b, c, at := updated(t)
	want := at.Add(defaultDelay)
	from := func(what string, st update.Status, expected time.Time) {
		t.Helper()
		if !st.SuspendFrom.Equal(expected) {
			t.Fatalf("%s : %v au lieu de %v (%+v)", what, st.SuspendFrom, expected, st)
		}
	}
	again(b, "ccc")
	st, err := b.p.Status()
	if err != nil {
		t.Fatal(err)
	}
	from("rien n'attend", st, time.Time{})
	from("pendant le délai", b.step(), want)

	b.s.SetSuspendDelay(0)
	from("délai nul", b.step(), time.Time{})
	b.s.SetSuspendDelay(store.DefaultSuspendDelay)

	// Waiting for less than ten minutes when the delay ends: nothing is suspended, the pages still reload.
	c.t = want.Add(-5 * time.Minute)
	restart(b, c)
	again(b, "ccc")
	from("avant l'échéance", b.step(), want)
	before := b.p.Revision()
	c.t = want
	st = b.step()
	from("échéance passée", st, time.Time{})
	if st.Suspended || b.p.Revision() == before {
		t.Fatal(st, before, b.p.Revision())
	}

	c.t = want.Add(-time.Hour)
	restart(b, c)
	again(b, "ccc")
	if err := b.p.Request(); err != nil {
		t.Fatal(err)
	}
	from("demandée", b.step(), time.Time{})
}
