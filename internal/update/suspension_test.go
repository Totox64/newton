package update_test

import (
	"context"
	"errors"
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

func released(t *testing.T, b *pilotBench, what string) {
	t.Helper()
	st, err := b.p.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Suspended || b.e.isHeld() {
		t.Fatalf("%s : toujours suspendu %+v", what, st)
	}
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

func TestBuildFailureReleases(t *testing.T) {
	b, _ := suspend(t)
	b.buildErr = update.BuildError{Output: "x"}
	b.e.set(engine.Activity{})
	b.step()
	released(t, b, "échec de construction")
}

func TestPostponedReleasesThenWaitsAFullDelay(t *testing.T) {
	b, c := suspend(t)
	b.buildErr = update.Postponed{Reason: "Dépôt distant injoignable.", Err: errors.New("x")}
	b.e.set(engine.Activity{})
	b.step()
	released(t, b, "report")
	b.e.set(engine.Activity{Agents: 1})
	b.pass() // retried at the next check
	c.advance(update.SuspendAfter - time.Second)
	if st := b.step(); st.Suspended {
		t.Fatal("suspendu avant un nouveau délai complet")
	}
	c.advance(time.Second)
	if st := b.step(); !st.Suspended {
		t.Fatalf("%+v", st)
	}
}

func TestSwitchingOffWhileWaitingReleasesAtOnce(t *testing.T) {
	b, _ := suspend(t)
	if err := b.p.SetAuto(false); err != nil {
		t.Fatal(err)
	}
	released(t, b, "coupure") // before any step
	if st := b.step(); st.Phase != "" {
		t.Fatalf("%+v", st)
	}
}

func TestSwitchingOffKeepsARequestedUpdateSuspended(t *testing.T) {
	b, c := waiting(t)
	if err := b.p.Request(); err != nil {
		t.Fatal(err)
	}
	b.step()
	c.advance(update.SuspendAfter)
	b.step()
	if err := b.p.SetAuto(false); err != nil {
		t.Fatal(err)
	}
	if st := b.step(); !st.Suspended || !b.e.isHeld() {
		t.Fatalf("%+v", st)
	}
}

// Whether the freeze would succeed or not, nothing is left of the update once switched off during the build.
func TestSwitchingOffDuringBuildReleases(t *testing.T) {
	for _, after := range []engine.Activity{{}, {Integrations: 1}} {
		b, _ := suspend(t)
		b.during = func() {
			b.p.SetAuto(false)
			released(t, b, "coupure pendant la construction")
			b.e.set(after)
		}
		b.e.set(engine.Activity{})
		if st := b.step(); st.Phase != "" || b.restarts != 0 || b.e.frozen {
			t.Fatalf("%+v %+v", after, st)
		}
		released(t, b, "après la construction")
	}
}

func TestVanishedVersionReleases(t *testing.T) {
	b, _ := suspend(t)
	b.newer = ""
	b.pass()
	released(t, b, "version disparue")
}

func TestResume(t *testing.T) {
	b, c := suspend(t)
	rev := b.p.Revision()
	b.p.Resume()
	released(t, b, "reprise")
	if b.p.Revision() == rev {
		t.Fatal("compteur immobile")
	}
	if st := b.step(); st.Phase != update.PhaseWaiting || st.Suspended {
		t.Fatalf("%+v", st)
	}
	c.advance(update.SuspendAfter - time.Second)
	if st := b.step(); st.Suspended {
		t.Fatal("suspension revenue trop tôt")
	}
	c.advance(time.Second)
	if st := b.step(); !st.Suspended || !b.e.isHeld() {
		t.Fatalf("%+v", st)
	}
}

// A stale page: resuming when nothing is suspended does nothing, not even to the delay.
func TestResumeWithoutSuspensionDoesNothing(t *testing.T) {
	b, c := waiting(t)
	b.p.Resume()
	b.auto()
	b.step()
	c.advance(6 * time.Minute)
	b.p.Resume()
	c.advance(4 * time.Minute)
	if st := b.step(); !st.Suspended {
		t.Fatalf("%+v", st)
	}
}

func TestResumeDuringBuildDoesNothing(t *testing.T) {
	b, _ := suspend(t)
	b.during = func() {
		b.p.Resume()
		if st, _ := b.p.Status(); !st.Suspended || !b.e.isHeld() {
			t.Errorf("relâché pendant la construction : %+v", st)
		}
	}
	b.e.set(engine.Activity{})
	if st := b.step(); st.Phase != update.PhaseStopping || !st.Suspended || !b.e.isHeld() {
		t.Fatalf("%+v", st)
	}
}

func TestVersionArrivedDuringSuspensionIsBuilt(t *testing.T) {
	b, _ := suspend(t)
	b.newer = "ccc"
	if st := b.pass(); !st.Suspended || st.Target != "ccc" {
		t.Fatalf("%+v", st)
	}
	b.e.set(engine.Activity{})
	if st := b.step(); st.Phase != update.PhaseStopping || !slices.Equal(b.builds, []string{"ccc"}) || !slices.Equal(b.e.holds, []bool{true}) {
		t.Fatalf("%+v %v %v", st, b.builds, b.e.holds)
	}
}

// Newton stopping during a build: agents must not start only to be cut.
func TestStopDuringBuildStaysHeld(t *testing.T) {
	b, _ := suspend(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.during = cancel
	b.buildErr = context.Canceled
	b.e.set(engine.Activity{})
	b.p.Step(ctx)
	if !b.e.isHeld() {
		t.Fatal("relâché à l'arrêt")
	}
}
