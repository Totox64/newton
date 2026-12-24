package update_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/forge"
	"newton/internal/update"
)

// ciBench is a pilot reading a simulated CI of main, with a simulated clock. The running version is "aaa".
type ciBench struct {
	*pilotBench
	clock   *clock
	commits []forge.CommitChecks // newest first
	hasCI   bool
	ciErr   error
}

func newCI(t *testing.T) *ciBench {
	t.Helper()
	b := &ciBench{pilotBench: newPilot(t), clock: &clock{time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}, hasCI: true}
	b.p.Now = func() time.Time { return b.clock.t }
	b.p.CI = func(_ context.Context, head string) (update.History, error) {
		if b.ciErr != nil {
			return update.History{}, b.ciErr
		}
		if head != b.commits[0].SHA {
			return update.History{}, errors.New("tête inattendue : " + head)
		}
		return update.History{Commits: slices.Clone(b.commits), HasCI: b.hasCI}, nil
	}
	return b
}

// main sets the commits of main, newest first, each written "sha:bucket" ("sha:" for no check).
func (b *ciBench) main(commits ...string) {
	b.commits = nil
	for _, c := range commits {
		sha, bucket, _ := strings.Cut(c, ":")
		k := forge.CommitChecks{SHA: sha}
		if bucket != "" {
			k.Checks = []forge.Check{{Name: "ci", Bucket: bucket, Link: "https://ci/" + sha}}
		}
		b.commits = append(b.commits, k)
	}
	b.newer = b.commits[0].SHA
}

// installed checks that the pilot switches to commit, built once and exactly.
func (b *ciBench) installed(st update.Status, commit string) {
	b.t.Helper()
	p := b.pending()
	if st.Phase != update.PhaseStopping || st.Target != commit || p == nil || p.Commit != commit ||
		!slices.Equal(b.builds, []string{commit}) {
		b.t.Fatalf("attendu %s : %+v %+v %v", commit, st, p, b.builds)
	}
}

func (b *ciBench) nothing(st update.Status) {
	b.t.Helper()
	if st.Phase == update.PhaseStopping || len(b.builds) != 0 || b.pending() != nil || b.e.isHeld() {
		b.t.Fatalf("rien ne devait partir : %+v %v", st, b.builds)
	}
}

func TestCIChoosesTheNewestGreenCommit(t *testing.T) {
	for name, c := range map[string]struct {
		main []string
		want string
	}{
		"tête verte":         {[]string{"b:pass"}, "b"},
		"A vert, B en cours": {[]string{"b:pending", "a:pass"}, "a"},
		"A vert, B rouge":    {[]string{"b:fail", "a:pass"}, "a"},
		"A vert, B annulé":   {[]string{"b:cancel", "a:pass"}, "a"},
		"A et B verts":       {[]string{"b:pass", "a:pass"}, "b"},
		"A rouge, B vert":    {[]string{"b:pass", "a:fail"}, "b"},
		"A en cours, B vert": {[]string{"b:pass", "a:pending"}, "b"},
		"B sans contrôle":    {[]string{"b:", "a:pass"}, "a"},
	} {
		b := newCI(t)
		b.auto()
		b.main(c.main...)
		st := b.pass()
		if st.Goal != c.want {
			t.Fatal(name, st)
		}
		b.installed(st, c.want)
	}
}

// A is still followed when B is merged during its CI, and does not wait for B.
func TestCIFollowsAnOlderCommitAfterAMerge(t *testing.T) {
	b := newCI(t)
	b.auto()
	b.main("a:pending")
	b.nothing(b.pass())
	b.main("b:pending", "a:pending")
	b.nothing(b.pass())
	b.main("b:pending", "a:pass")
	b.installed(b.pass(), "a")
	// Once A runs, B is installed when green.
	b.p = &update.Pilot{Store: b.s, Engine: b.e, Dir: b.d, Commit: "a", CI: b.p.CI, Check: b.p.Check, Build: b.p.Build,
		Restart: func() {}}
	b.main("b:pass")
	if st := b.pass(); st.Phase != update.PhaseStopping || st.Target != "b" {
		t.Fatalf("%+v", st)
	}
}

// A newer green commit replaces the target while waiting for calm, without restarting the delay.
func TestCINewerGreenReplacesTheTarget(t *testing.T) {
	b := newCI(t)
	b.auto()
	b.e.set(engine.Activity{Agents: 1})
	b.main("a:pass")
	b.pass()
	b.clock.advance(update.SuspendAfter - time.Minute)
	b.main("b:pass", "a:pass")
	if st := b.pass(); st.Target != "b" || st.Suspended {
		t.Fatalf("%+v", st)
	}
	b.clock.advance(time.Minute)
	if st := b.step(); !st.Suspended {
		t.Fatalf("le délai est reparti de zéro : %+v", st)
	}
	b.e.set(engine.Activity{})
	b.installed(b.step(), "b")
}

// The commit built and switched to is the chosen one, even if main moves on meanwhile.
func TestCIBuildsExactlyTheTarget(t *testing.T) {
	b := newCI(t)
	b.auto()
	b.main("b:pending", "a:pass")
	b.during = func() { b.main("c:pass", "b:pass", "a:pass") }
	b.installed(b.pass(), "a")
}

func TestCIFailedTargetNeverFallsBack(t *testing.T) {
	b := newCI(t)
	b.auto()
	b.buildErr = update.BuildError{Output: "boum"}
	b.main("b:pass", "a:pass")
	b.pass()
	for range 3 {
		b.pass()
	}
	if !slices.Equal(b.builds, []string{"b"}) {
		t.Fatal(b.builds)
	}
	b.main("c:fail", "b:pass", "a:pass")
	if st := b.pass(); st.Goal != "b" || !st.GoalFailed || st.NewerFailed || st.Busy() || len(b.builds) != 1 {
		t.Fatalf("%+v %v", st, b.builds)
	}
	b.buildErr = nil
	b.main("d:pass", "c:fail", "b:pass", "a:pass")
	if st := b.pass(); st.Phase != update.PhaseStopping || st.Target != "d" {
		t.Fatalf("%+v", st)
	}
}

// Waiting for the CI never suspends launches, and red is not a failed update.
func TestCIWaitingAndRedSuspendNothing(t *testing.T) {
	for _, bucket := range []string{"pending", "fail"} {
		b := newCI(t)
		b.auto()
		b.e.set(engine.Activity{Agents: 1})
		b.main("a:" + bucket)
		b.pass()
		b.clock.advance(time.Hour)
		st := b.pass()
		b.nothing(st)
		tickets, _ := b.s.TicketsByProject(1)
		if st.Busy() || st.NewerFailed || st.Last != nil || len(tickets) != 0 || len(b.e.holds) != 0 ||
			st.Newer != "a" || st.Goal != "" || st.CILink != "https://ci/a" {
			t.Fatalf("%s %+v %v", bucket, st, b.e.holds)
		}
		if failed, _ := b.s.FailedUpdate("a"); failed {
			t.Fatal("marquée en échec")
		}
	}
}

// A red CI started again and green makes the commit installable.
func TestCIRedThenGreen(t *testing.T) {
	b := newCI(t)
	b.auto()
	b.main("a:fail")
	st := b.pass()
	if st.HeadCI != update.CIRed {
		t.Fatalf("%+v", st)
	}
	b.nothing(st)
	rev := b.p.Revision()
	b.main("a:pass")
	b.installed(b.pass(), "a")
	if b.p.Revision() == rev {
		t.Fatal("la page ne se recharge pas")
	}
}

// The page reloads when only the state of the CI changes.
func TestCIChangeBumpsTheRevision(t *testing.T) {
	b := newCI(t)
	b.main("a:pending")
	b.pass()
	rev := b.p.Revision()
	b.pass()
	if b.p.Revision() != rev {
		t.Fatal("rien n'a changé")
	}
	b.main("a:fail")
	b.pass()
	if b.p.Revision() == rev {
		t.Fatal("état de la CI")
	}
}

func TestCIRepositoryWithoutCI(t *testing.T) {
	b := newCI(t)
	b.auto()
	b.hasCI = false
	b.main("b:", "a:")
	st := b.pass()
	if st.HeadCI != update.CIRunning {
		t.Fatalf("%+v", st)
	}
	b.nothing(st)
	b.clock.advance(update.CIAppears - time.Second)
	b.nothing(b.pass())
	b.clock.advance(time.Second)
	b.installed(b.pass(), "b")
}

// In a repository with a CI, a commit without any check is never installed alone.
func TestCICommitWithoutChecksIsNotInstalled(t *testing.T) {
	b := newCI(t)
	b.auto()
	b.main("b:")
	b.pass()
	b.clock.advance(time.Hour)
	st := b.pass()
	b.nothing(st)
	if st.HeadCI != update.CINone {
		t.Fatalf("%+v", st)
	}
}

func TestCIUnreadable(t *testing.T) {
	b := newCI(t)
	b.auto()
	b.e.set(engine.Activity{Agents: 1})
	b.main("a:pass")
	b.pass()
	b.clock.advance(update.SuspendAfter)
	if st := b.step(); !st.Suspended {
		t.Fatalf("%+v", st)
	}
	// The commit read green before is no longer a target.
	b.ciErr = errors.New("gh api graphql : not logged in")
	st := b.pass()
	if st.HeadCI != update.CIUnreadable || !strings.Contains(st.CIReason, "not logged in") || st.Goal != "" || st.Phase != "" {
		t.Fatalf("%+v", st)
	}
	b.nothing(st)
	// The remote itself cannot be read: same thing.
	check := b.p.Check
	b.ciErr = nil
	b.pass()
	b.p.Check = func(context.Context) (string, error) { return "", errors.New("pas de réseau") }
	if st := b.pass(); st.HeadCI != update.CIUnreadable || !strings.Contains(st.CIReason, "pas de réseau") || st.Phase != "" {
		t.Fatalf("%+v", st)
	}
	b.p.Check = check
	b.e.set(engine.Activity{})
	b.installed(b.pass(), "a")
}

func TestCITooManyChecks(t *testing.T) {
	b := newCI(t)
	b.auto()
	b.main("a:pass")
	b.commits[0].Truncated = true
	st := b.pass()
	if st.HeadCI != update.CIUnreadable || st.CIReason == "" {
		t.Fatalf("%+v", st)
	}
	b.nothing(st)
}
