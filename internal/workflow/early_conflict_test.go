package workflow_test

import (
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

// waiting is a ticket ready to be launched: branch created, agent reached in the ordinary course.
func waiting(step, agent, cause string) store.Ticket {
	t := tk(step, "idle", agent)
	t.Branch, t.Motive, t.Cause = "newton/1-x", store.MotiveNormal, cause
	return t
}

// run plays the successful run of the agent the ticket waits for.
func run(t store.Ticket, o workflow.Outcome) store.Ticket {
	t.State = "running"
	return workflow.Done(t, o, false)
}

func TestNeedsMergeCheck(t *testing.T) {
	with := func(change func(*store.Ticket)) store.Ticket {
		x := waiting("revue", "relecteur", store.CauseFirst)
		change(&x)
		return x
	}
	cases := []struct {
		name string
		t    store.Ticket
		want bool
	}{
		{"avant la revue", with(func(*store.Ticket) {}), true},
		{"avant la recette", waiting("recette", "testeur", store.CauseFirst), true},
		{"développeur", waiting("developpement", "developpeur", store.CauseFirst), false},
		{"architecte", waiting("specification", "architecte", store.CauseFirst), false},
		{"revue en cours", with(func(x *store.Ticket) { x.State = "running" }), false},
		{"question posée", with(func(x *store.Ticket) { x.State = "question" }), false},
		{"sans branche", with(func(x *store.Ticket) { x.Branch = "" }), false},
		{"correctif de CI ou de conflit", with(func(x *store.Ticket) { x.CIFix = true }), false},
		{"après une réponse", with(func(x *store.Ticket) { x.Motive = store.MotiveQuestion }), false},
		{"après une relance", with(func(x *store.Ticket) { x.Motive = store.MotiveRetry }), false},
		{"après une reprise", with(func(x *store.Ticket) { x.Motive = store.MotiveResume }), false},
	}
	for _, c := range cases {
		if got := workflow.NeedsMergeCheck(c.t); got != c.want {
			t.Errorf("%s : %v, attendu %v", c.name, got, c.want)
		}
	}
}

func TestEarlyConflictBeforeReview(t *testing.T) {
	x := waiting("revue", "relecteur", store.CauseFirst)
	x.Feedback, x.FeedbackFrom, x.ReviewedSHA, x.TestedSHA = "commentaire", "recette", "r", "v"
	y := workflow.EarlyConflict(x)
	if y.Agent != "developpeur" || y.Step != "developpement" || y.State != "idle" || y.Motive != store.MotiveNormal ||
		y.Cause != store.CauseEarlyConflict || y.HeldAgent != "relecteur" || y.HeldCause != store.CauseFirst ||
		y.CIFix || y.Feedback != "commentaire" || y.FeedbackFrom != "recette" || y.ReviewedSHA != "r" ||
		y.TestedSHA != "v" {
		t.Fatalf("%+v", y)
	}
	o := done("")
	o.PRTitle = "fix: intégration de main"
	y.PRTitle = "feat: titre d'origine"
	z := run(y, o)
	// The review then runs as it would have without the conflict, with the earlier cause.
	if z.Agent != "relecteur" || z.State != "idle" || z.Cause != store.CauseFirst || z.HeldAgent != "" || z.HeldCause != "" ||
		z.CIFix || z.PRTitle != "feat: titre d'origine" {
		t.Fatalf("%+v", z)
	}
	if v := run(z, done("ok")); v.Agent != "testeur" || v.Cause != store.CauseFirst {
		t.Fatalf("%+v", v)
	}
}

func TestEarlyConflictBeforeRecette(t *testing.T) {
	for _, c := range []struct {
		verdict, agent, cause string
	}{
		{"ok", "testeur", store.CauseFirst},
		{"retour", "developpeur", store.CauseReviewer},
	} {
		x := workflow.EarlyConflict(waiting("recette", "testeur", store.CauseFirst))
		if x.HeldAgent != "testeur" || x.Agent != "developpeur" || x.Cause != store.CauseEarlyConflict {
			t.Fatalf("%+v", x)
		}
		y := run(x, done(""))
		if y.Agent != "relecteur" || y.Cause != store.CauseEarlyConflict || y.HeldAgent != "testeur" || y.HeldCause != store.CauseFirst {
			t.Fatalf("%+v", y)
		}
		z := run(y, done(c.verdict))
		if z.Agent != c.agent || z.State != "idle" || z.Cause != c.cause || z.HeldAgent != "" || z.HeldCause != "" {
			t.Fatalf("%s : %+v", c.verdict, z)
		}
	}
}

// A second conflict while the first one is being handled keeps the cause the ticket had before both.
func TestEarlyConflictKeepsTheFirstCause(t *testing.T) {
	x := workflow.EarlyConflict(waiting("recette", "testeur", store.CauseTester))
	x = workflow.EarlyConflict(run(x, done("")))
	if x.HeldAgent != "testeur" || x.HeldCause != store.CauseTester {
		t.Fatalf("%+v", x)
	}
}

// Conflicts in a row, early or found at integration, never stop the ticket.
func TestConflictsInARowNeverStopTheTicket(t *testing.T) {
	x := workflow.EarlyConflict(waiting("revue", "relecteur", store.CauseFirst))
	for range 4 {
		x = workflow.EarlyConflict(run(run(x, done("")), done("ok")))
		if x.State != "idle" || x.Agent != "developpeur" || x.Error != "" || x.Cause != store.CauseEarlyConflict {
			t.Fatalf("%+v", x)
		}
	}
	x.Step, x.Agent, x.State = "integration", "", "ci"
	x.HeldAgent, x.HeldCause = "", ""
	late := workflow.Conflict(x, "main", "sha")
	if late.State != "idle" || late.Agent != "developpeur" || late.Error != "" || late.Cause != store.CauseConflict {
		t.Fatalf("%+v", late)
	}
}

func TestSendBackForgetsTheEarlyConflict(t *testing.T) {
	x := waiting("recette", "", store.CauseFirst)
	x.State, x.HeldAgent, x.HeldCause = "validation", "testeur", store.CauseFirst
	y, err := workflow.SendBack(x, "corrige")
	if err != nil || y.HeldAgent != "" || y.HeldCause != "" {
		t.Fatalf("%+v %v", y, err)
	}
}
