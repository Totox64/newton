package update_test

import (
	"errors"
	"slices"
	"testing"

	"newton/internal/engine"
	"newton/internal/update"
)

// bothSwitches runs the test with automatic updates off then on: the button behaves the same.
func bothSwitches(t *testing.T, f func(t *testing.T, b *ciBench)) {
	for name, auto := range map[string]bool{"coupé": false, "activé": true} {
		t.Run(name, func(t *testing.T) {
			b := newCI(t)
			if auto {
				b.auto()
			}
			f(t, b)
		})
	}
}

func (b *ciBench) request() {
	b.t.Helper()
	if err := b.p.Request(); err != nil {
		b.t.Fatal(err)
	}
}

func (b *ciBench) force(commit string) {
	b.t.Helper()
	if err := b.p.Force(commit); err != nil {
		b.t.Fatal(err)
	}
}

// With a target, the button installs it without warning, even if the head is red or running.
func TestButtonInstallsTheTarget(t *testing.T) {
	for _, head := range []string{"fail", "pending"} {
		bothSwitches(t, func(t *testing.T, b *ciBench) {
			b.e.set(engine.Activity{Agents: 1})
			b.main("b:"+head, "a:pass")
			st := b.pass()
			if st.Confirm != "" || b.p.Force("b") == nil {
				t.Fatalf("%+v", st)
			}
			if !st.Busy() {
				b.request()
			}
			b.e.set(engine.Activity{})
			b.installed(b.step(), "a")
		})
	}
}

// Without a target but with a running candidate, the request waits for the CI, across merges.
func TestButtonWaitsForTheCI(t *testing.T) {
	bothSwitches(t, func(t *testing.T, b *ciBench) {
		b.e.set(engine.Activity{Agents: 1})
		b.main("a:pending")
		if st := b.pass(); st.Confirm != "" {
			t.Fatalf("%+v", st)
		}
		b.request()
		st := b.step()
		if st.Phase != update.PhaseCI || !st.Busy() || st.Waiting != "" || st.Confirm != "" || b.p.Request() == nil {
			t.Fatalf("%+v", st)
		}
		b.clock.advance(update.SuspendAfter * 3)
		b.main("b:pending", "a:pending")
		st = b.pass()
		b.nothing(st)
		if st.Phase != update.PhaseCI || len(b.e.holds) != 0 {
			t.Fatalf("%+v %v", st, b.e.holds)
		}
		// The first green candidate starts the wait for calm, whose delay starts now.
		b.main("b:pending", "a:pass")
		if st = b.pass(); st.Phase != update.PhaseWaiting || st.Target != "a" || st.Suspended {
			t.Fatalf("%+v", st)
		}
		b.e.set(engine.Activity{})
		b.installed(b.step(), "a")
	})
}

func TestButtonTakesTheNewestGreen(t *testing.T) {
	b := newCI(t)
	b.main("b:pending", "a:pending")
	b.pass()
	b.request()
	b.main("b:pass", "a:pass")
	b.installed(b.pass(), "b")
}

// A request is dropped when every candidate ends without green, and the settings say so.
func TestButtonDroppedWhenEverythingIsRed(t *testing.T) {
	bothSwitches(t, func(t *testing.T, b *ciBench) {
		b.main("b:pending", "a:pending")
		b.pass()
		b.request()
		b.main("b:pending", "a:fail")
		if st := b.pass(); st.Phase != update.PhaseCI || st.Dropped {
			t.Fatalf("%+v", st)
		}
		b.main("b:fail", "a:fail")
		st := b.pass()
		b.nothing(st)
		if st.Busy() || !st.Dropped || st.Confirm != "b" {
			t.Fatalf("%+v", st)
		}
		if st = b.pass(); !st.Dropped {
			t.Fatalf("le message disparaît : %+v", st)
		}
		b.main("c:pending", "b:fail", "a:fail")
		if st = b.pass(); st.Dropped {
			t.Fatalf("nouvelle tête : %+v", st)
		}
		b.request()
		b.main("c:fail", "b:fail", "a:fail")
		b.pass()
		b.main("c:pass", "b:fail", "a:fail")
		st = b.pass()
		if st.Dropped || (b.pending() != nil) != st.Auto {
			t.Fatalf("la demande abandonnée ne repart pas : %+v", st)
		}
	})
}

func TestButtonNeedsAConfirmationOnRedOrUnreadable(t *testing.T) {
	for name, set := range map[string]func(*ciBench){
		"rouge":         func(b *ciBench) { b.main("b:fail", "a:fail") },
		"annulée":       func(b *ciBench) { b.main("b:cancel") },
		"sans contrôle": func(b *ciBench) { b.main("b:"); b.clock.advance(update.CIAppears) },
		"illisible":     func(b *ciBench) { b.main("b:pass"); b.ciErr = errors.New("gh absent") },
	} {
		t.Run(name, func(t *testing.T) {
			bothSwitches(t, func(t *testing.T, b *ciBench) {
				b.main("b:")
				b.pass() // first sight of b
				set(b)
				st := b.pass()
				b.nothing(st)
				if st.Confirm != "b" {
					t.Fatalf("%+v", st)
				}
				if b.p.Request() == nil {
					t.Fatal("demande acceptée sans confirmation")
				}
				for _, wrong := range []string{"", "a", "zzz"} {
					if b.p.Force(wrong) == nil {
						t.Fatal("accepté", wrong)
					}
				}
				b.nothing(b.step()) // cancelling changes nothing
				b.e.set(engine.Activity{Agents: 1})
				b.force("b")
				if st = b.step(); st.Phase != update.PhaseWaiting || st.Target != "b" || st.Confirm != "" || b.p.Force("b") == nil {
					t.Fatalf("%+v", st)
				}
				b.e.set(engine.Activity{})
				b.installed(b.pass(), "b")
			})
		})
	}
}

// The agreement covers one commit: a newer green one replaces it, another red one never does.
func TestForcedCommit(t *testing.T) {
	bothSwitches(t, func(t *testing.T, b *ciBench) {
		b.e.set(engine.Activity{Agents: 1})
		b.main("b:fail", "a:fail")
		b.pass()
		b.force("b")
		b.main("c:fail", "b:fail", "a:fail")
		if st := b.pass(); st.Target != "b" || st.Phase != update.PhaseWaiting {
			t.Fatalf("%+v", st)
		}
		b.main("c:fail", "b:fail", "a:pass") // older: it does not replace b
		if st := b.pass(); st.Target != "b" {
			t.Fatalf("%+v", st)
		}
		b.main("d:pass", "c:fail", "b:fail", "a:pass")
		if st := b.pass(); st.Target != "d" {
			t.Fatalf("%+v", st)
		}
		// Replaced for good: b does not come back when d turns red.
		b.main("d:fail", "c:fail", "b:fail")
		st := b.pass()
		b.nothing(st)
		if st.Busy() {
			t.Fatalf("%+v", st)
		}
	})
}

func TestForcedCommitDropped(t *testing.T) {
	// No longer in main.
	b := newCI(t)
	b.e.set(engine.Activity{Agents: 1})
	b.main("b:fail")
	b.pass()
	b.force("b")
	b.main("x:fail")
	st := b.pass()
	b.e.set(engine.Activity{})
	b.nothing(b.step())
	if st.Busy() || !st.Dropped {
		t.Fatalf("%+v", st)
	}
	// After a failure.
	b = newCI(t)
	b.buildErr = update.BuildError{Output: "boum"}
	b.main("b:fail")
	b.pass()
	b.force("b")
	st = b.step()
	b.step()
	if !slices.Equal(b.builds, []string{"b"}) || st.Busy() || st.Goal != "" || st.Confirm != "b" || !st.NewerFailed {
		t.Fatalf("%+v %v", st, b.builds)
	}
}

// A waiting request is kept when the CI becomes unreadable, and can then be forced.
func TestButtonUnreadableWhileWaiting(t *testing.T) {
	bothSwitches(t, func(t *testing.T, b *ciBench) {
		b.main("a:pending")
		b.pass()
		b.request()
		b.ciErr = errors.New("réseau coupé")
		st := b.pass()
		b.nothing(st)
		if st.Phase != update.PhaseCI || st.Confirm != "a" {
			t.Fatalf("%+v", st)
		}
		b.force("a")
		b.installed(b.step(), "a")
	})
}

func TestButtonUnreadableThenGreen(t *testing.T) {
	b := newCI(t)
	b.main("a:pending")
	b.pass()
	b.request()
	b.ciErr = errors.New("réseau coupé")
	b.pass()
	b.ciErr = nil
	b.main("a:pass")
	b.installed(b.pass(), "a")
}

// Without a CI to read, nothing changes.
func TestForceRefusedWithoutCI(t *testing.T) {
	b := newPilot(t)
	b.pass()
	if st, _ := b.p.Status(); st.Confirm != "" || st.Goal != "" || st.HeadCI != "" || b.p.Force("bbb") == nil {
		t.Fatalf("%+v", st)
	}
}
