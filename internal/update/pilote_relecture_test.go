package update_test

import (
	"context"
	"testing"
	"time"

	"newton/internal/update"
)

func TestCIRereadRhythm(t *testing.T) {
	b := newCI(t)
	for _, c := range []struct {
		main []string
		want time.Duration
	}{
		{[]string{"a:pending"}, time.Minute},
		{[]string{"b:pass", "a:pending"}, time.Minute},
		{[]string{"a:fail"}, update.Interval},
		{[]string{"a:pass"}, update.Interval},
	} {
		b.main(c.main...)
		b.p.CheckNow(context.Background())
		if got := b.p.NextCheck(); got != c.want {
			t.Fatal(c.main, got)
		}
	}
	if update.Interval > 15*time.Minute {
		t.Fatal(update.Interval)
	}
	if got := newPilot(t).p.NextCheck(); got != update.Interval {
		t.Fatal("sans CI", got)
	}
}

// The quick reread does not try a postponed build again, unless the target changed.
func TestCIQuickRereadKeepsAPostponedBuild(t *testing.T) {
	b := newCI(t)
	b.auto()
	b.buildErr = update.Postponed{Reason: "Dépôt distant injoignable.", Err: context.DeadlineExceeded}
	b.main("b:pending", "a:pass")
	b.pass()
	b.p.Recheck(context.Background())
	if st := b.step(); st.Postponed == "" || len(b.builds) != 1 {
		t.Fatalf("%+v %v", st, b.builds)
	}
	// Unreadable then readable again: same target, still postponed.
	b.ciErr = context.DeadlineExceeded
	b.p.Recheck(context.Background())
	b.step()
	b.ciErr = nil
	b.p.Recheck(context.Background())
	if st := b.step(); st.Postponed == "" || len(b.builds) != 1 {
		t.Fatalf("%+v %v", st, b.builds)
	}
	b.buildErr = nil
	b.main("b:pass", "a:pass")
	b.p.Recheck(context.Background())
	if st := b.step(); st.Postponed != "" || st.Phase != update.PhaseStopping || st.Target != "b" {
		t.Fatalf("%+v", st)
	}
}
