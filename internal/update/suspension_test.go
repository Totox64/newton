package update_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/update"
)

type clock struct{ t time.Time }

func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

// waiting returns a bench with a newer version, one agent running and a simulated clock.
func waiting(t *testing.T) (*pilotBench, *clock) {
	t.Helper()
	b := newPilot(t)
	c := &clock{time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)}
	b.p.Now = func() time.Time { return c.t }
	b.e.set(engine.Activity{Agents: 1})
	b.p.CheckNow(context.Background())
	return b, c
}

// suspend brings an automatic update to the suspension.
func suspend(t *testing.T) (*pilotBench, *clock) {
	t.Helper()
	b, c := waiting(t)
	b.auto()
	b.step()
	c.advance(update.SuspendAfter)
	if st := b.step(); !st.Suspended || !b.e.isHeld() {
		t.Fatalf("pas suspendu : %+v", st)
	}
	return b, c
}

func TestSuspendsAfterTenMinutes(t *testing.T) {
	if update.SuspendAfter != 10*time.Minute {
		t.Fatal(update.SuspendAfter)
	}
	for _, button := range []bool{false, true} {
		b, c := waiting(t)
		if button {
			if err := b.p.Request(); err != nil {
				t.Fatal(err)
			}
		} else {
			b.auto()
		}
		b.step()
		c.advance(update.SuspendAfter - time.Second)
		if st := b.step(); st.Suspended || b.e.isHeld() {
			t.Fatal(button, "suspendu trop tôt")
		}
		c.advance(time.Second)
		if st := b.step(); !st.Suspended || !b.e.isHeld() || st.Phase != update.PhaseWaiting {
			t.Fatalf("%v %+v", button, st)
		}
		b.step()
		if !slices.Equal(b.e.holds, []bool{true}) {
			t.Fatal(b.e.holds)
		}
	}
}

func TestNewerVersionDoesNotRestartTheDelay(t *testing.T) {
	b, c := waiting(t)
	b.auto()
	b.step()
	c.advance(6 * time.Minute)
	b.newer = "ccc"
	b.pass()
	c.advance(4 * time.Minute)
	if st := b.step(); !st.Suspended || st.Target != "ccc" {
		t.Fatalf("%+v", st)
	}
}

func TestCalmLostDuringBuildDoesNotRestartTheDelay(t *testing.T) {
	b, c := waiting(t)
	b.auto()
	b.step()
	c.advance(6 * time.Minute)
	b.during = func() { b.e.set(engine.Activity{Agents: 1}) }
	b.e.set(engine.Activity{})
	if st := b.step(); st.Phase != update.PhaseWaiting || st.Suspended {
		t.Fatalf("%+v", st)
	}
	c.advance(4 * time.Minute)
	if st := b.step(); !st.Suspended {
		t.Fatalf("%+v", st)
	}
}

func TestCalmBeforeTheDelayNeverHolds(t *testing.T) {
	b, c := waiting(t)
	b.auto()
	b.step()
	c.advance(9 * time.Minute)
	b.e.set(engine.Activity{})
	if st := b.step(); st.Phase != update.PhaseStopping || st.Suspended || len(b.e.holds) != 0 {
		t.Fatalf("%+v %v", st, b.e.holds)
	}
}

func TestUnavailableNeverSuspends(t *testing.T) {
	b, c := waiting(t)
	b.auto()
	b.p = b.pilot("Instance de test.")
	b.p.Now = func() time.Time { return c.t }
	b.pass()
	c.advance(time.Hour)
	if st := b.step(); st.Suspended || len(b.e.holds) != 0 {
		t.Fatalf("%+v %v", st, b.e.holds)
	}
}

func TestRevisionFollowsSuspensionAndCounts(t *testing.T) {
	b, c := waiting(t)
	b.auto()
	b.step()
	before := b.p.Revision()
	c.advance(update.SuspendAfter)
	b.step()
	suspended := b.p.Revision()
	b.e.set(engine.Activity{Agents: 2})
	b.step()
	if suspended == before || b.p.Revision() == suspended {
		t.Fatal(before, suspended, b.p.Revision())
	}
}
