package workflow_test

import (
	"testing"
	"time"

	"newton/internal/forge"
	"newton/internal/store"
	"newton/internal/workflow"
)

func rerunStatus(sha string, checks ...forge.Check) forge.Status {
	return forge.Status{State: "OPEN", Mergeable: "MERGEABLE", HeadSHA: sha, Checks: checks}
}

func TestDecideRerun(t *testing.T) {
	chk := func(name, bucket, link string) forge.Check {
		return forge.Check{Name: name, Bucket: bucket, Link: link}
	}
	asked := store.Ticket{CIRerunSHA: "a", CIRerunChecks: store.NewCIRerunChecks([]store.CIRerunCheck{{Name: "test", Link: "old1"}, {Name: "lint", Link: "old2"}})}
	done := store.Ticket{CIRerunSHA: "a"}
	conflict := rerunStatus("a", chk("test", "fail", "old1"))
	conflict.Mergeable = "CONFLICTING"
	merged := rerunStatus("a")
	merged.State = "MERGED"
	cases := []struct {
		name  string
		t     store.Ticket
		s     forge.Status
		since time.Duration
		want  workflow.Decision
	}{
		{"first red", store.Ticket{}, rerunStatus("a", chk("test", "fail", "old1")), 0, workflow.Rerun},
		{"old red still shown", asked, rerunStatus("a", chk("test", "fail", "old1"), chk("lint", "fail", "old2")), time.Minute, workflow.Wait},
		{"old red for too long", asked, rerunStatus("a", chk("test", "fail", "old1"), chk("lint", "fail", "old2")), 2 * time.Hour, workflow.Stuck},
		{"one run of two up to date", asked, rerunStatus("a", chk("test", "pass", "new1"), chk("lint", "fail", "old2")), 0, workflow.Wait},
		{"rerun check missing", asked, rerunStatus("a", chk("test", "pass", "new1")), 0, workflow.Wait},
		{"no check at all", asked, rerunStatus("a"), 10 * time.Minute, workflow.Wait},
		{"new run red", asked, rerunStatus("a", chk("test", "fail", "new1"), chk("lint", "pass", "new2")), 0, workflow.Red},
		{"new run green", asked, rerunStatus("a", chk("test", "pass", "new1"), chk("lint", "pass", "new2")), 0, workflow.Merge},
		{"new run pending", asked, rerunStatus("a", chk("test", "pending", "new1"), chk("lint", "pass", "new2")), 0, workflow.Wait},
		{"second red on the commit", done, rerunStatus("a", chk("test", "fail", "x")), 0, workflow.Red},
		{"new commit", done, rerunStatus("b", chk("test", "fail", "x")), 0, workflow.Rerun},
		{"new commit while waiting", asked, rerunStatus("b", chk("test", "fail", "x")), 0, workflow.Rerun},
		{"conflict", asked, conflict, 0, workflow.Conflicting},
		{"merged outside", asked, merged, 0, workflow.MergedOutside},
	}
	for _, c := range cases {
		if got := workflow.DecideRerun(c.t, c.s, workflow.Decide(c.s, c.since), c.since); got != c.want {
			t.Errorf("%s : %s au lieu de %s", c.name, got, c.want)
		}
	}
}

func TestCIRerunForgotten(t *testing.T) {
	tk := store.Ticket{State: "ci", CIRerunSHA: "a", CIRerunChecks: store.NewCIRerunChecks([]store.CIRerunCheck{{Name: "test", Link: "l"}})}
	for name, got := range map[string]store.Ticket{
		"red":      workflow.CIRed(tk, "logs", "test", "a"),
		"conflict": workflow.Conflict(tk, "main", "a"),
		"closed":   workflow.ClosedOutside(tk),
	} {
		if got.CIRerunChecks != "" || got.CIRerunSHA != "a" {
			t.Errorf("%s : %+v", name, got)
		}
	}
}
