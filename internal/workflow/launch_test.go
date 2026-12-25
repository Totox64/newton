package workflow_test

import (
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

// launched is a ticket in front of an agent, in the cycle cause.
func launched(step, state, agent, cause string) store.Ticket {
	t := tk(step, state, agent)
	t.Cause, t.Motive = cause, store.MotiveQuestion
	return t
}

func must(t store.Ticket, err error) store.Ticket {
	if err != nil {
		panic(err)
	}
	return t
}

func sentBack(step, state, agent, errMsg string) store.Ticket {
	t := launched(step, state, agent, store.CauseFirst)
	t.Error = errMsg
	return must(workflow.SendBack(t, "corrige"))
}

func changed(part string) store.Ticket {
	next, _, err := workflow.RequestChange(launched("specification", "validation", "", store.CauseFirst), part, "change", true)
	return must(next, err)
}

func TestLaunchCauseAndMotive(t *testing.T) {
	const (
		normal = store.MotiveNormal
		asked  = store.MotiveQuestion // left untouched
	)
	cases := []struct {
		name          string
		got           store.Ticket
		cause, motive string
	}{
		{"entrée dans le workflow", workflow.Start(store.Ticket{Step: "backlog"}), store.CauseFirst, normal},
		{"entrée après un échec", workflow.Start(store.Ticket{Step: "backlog", Motive: store.MotiveRetry}), store.CauseFirst, store.MotiveRetry},
		{"analyste", workflow.Done(launched("specification", "running", "analyste", store.CauseChange), done(""), false), store.CauseChange, normal},
		{"designer", workflow.Done(launched("specification", "running", "designer", store.CauseChange), done(""), false), store.CauseChange, normal},
		{"architecte, point d'arrêt", workflow.Done(launched("specification", "running", "architecte", store.CauseChange), done(""), false), store.CauseChange, asked},
		{"architecte, autonome", workflow.Done(launched("specification", "running", "architecte", store.CauseChange), done(""), true), store.CauseFirst, normal},
		{"spécification validée", must(workflow.Validate(launched("specification", "validation", "", store.CauseChange))), store.CauseFirst, normal},
		{"modification de la spec", changed("spec"), store.CauseChange, normal},
		{"modification du design", changed("design"), store.CauseChange, normal},
		{"modification de l'architecture", changed("architecture"), store.CauseChange, normal},
		{"développeur", workflow.Done(launched("developpement", "running", "developpeur", store.CauseCI), done(""), false), store.CauseCI, normal},
		{"relecteur ok", workflow.Done(launched("revue", "running", "relecteur", store.CauseTester), done("ok"), false), store.CauseTester, normal},
		{"testeur retour", workflow.Done(launched("recette", "running", "testeur", store.CauseConflict), done("retour"), false), store.CauseTester, normal},
		{"ci", workflow.CIRed(launched("integration", "ci", "", store.CauseFirst), "journal", "test", "sha"), store.CauseCI, normal},
		{"conflit", workflow.Conflict(launched("integration", "ci", "", store.CauseTester), "main", "sha"), store.CauseConflict, normal},
		{"renvoi depuis la recette", sentBack("recette", "validation", "", ""), store.CauseUser, normal},
		{"renvoi depuis les fichiers de CI", sentBack("revue", "cifiles", "relecteur", ""), store.CauseUser, normal},
		{"renvoi faute de commit", sentBack("integration", "failed", "", workflow.NoCommitPrefix+" par rapport à main."), store.CauseUser, normal},
		{"échec relancé", workflow.Failed(launched("developpement", "running", "developpeur", store.CauseConflict), "x"), store.CauseConflict, store.MotiveRetry},
		{"interruption", workflow.Interrupted(launched("developpement", "running", "developpeur", store.CauseConflict)), store.CauseConflict, store.MotiveResume},
	}
	for _, c := range cases {
		if c.got.Cause != c.cause || c.got.Motive != c.motive {
			t.Errorf("%s: cause %q motif %q, attendu %q %q", c.name, c.got.Cause, c.got.Motive, c.cause, c.motive)
		}
	}
}

// A return of the Reviewer opens a cycle only during the first realisation.
func TestReviewerReturnCause(t *testing.T) {
	for in, want := range map[string]string{
		store.CauseFirst: store.CauseReviewer, store.CauseReviewer: store.CauseReviewer, store.CauseTester: store.CauseTester,
		store.CauseCI: store.CauseCI, store.CauseConflict: store.CauseConflict, store.CauseUser: store.CauseUser, "": "",
	} {
		got := workflow.Done(launched("revue", "running", "relecteur", in), done("retour"), false)
		if got.Agent != "developpeur" || got.Cause != want || got.Motive != store.MotiveNormal {
			t.Errorf("%q: cause %q motif %q, attendu %q", in, got.Cause, got.Motive, want)
		}
	}
}

// A cap stops the ticket instead of returning it: « Relancer » then runs the fix of that return.
func TestRetryAfterACapKeepsTheCauseOfTheReturn(t *testing.T) {
	capped := func(agent, cause string) store.Ticket {
		x := launched("recette", "running", agent, cause)
		x.Returns = workflow.MaxReturns
		return workflow.Done(x, done("retour"), false)
	}
	integration := func(rule func(store.Ticket) store.Ticket) store.Ticket {
		x := launched("integration", "ci", "", store.CauseFirst)
		for range workflow.MaxCIFailures {
			x = rule(x)
		}
		return x
	}
	for _, c := range []struct {
		name  string
		in    store.Ticket
		cause string
	}{
		{"testeur", capped("testeur", store.CauseFirst), store.CauseTester},
		{"relecteur", capped("relecteur", store.CauseFirst), store.CauseReviewer},
		{"ci", integration(func(x store.Ticket) store.Ticket { return workflow.CIRed(x, "j", "test", "sha") }), store.CauseCI},
		{"conflit", integration(func(x store.Ticket) store.Ticket { return workflow.Conflict(x, "main", "sha") }), store.CauseConflict},
	} {
		if c.in.State != "failed" {
			t.Fatalf("%s: pas arrêté : %+v", c.name, c.in)
		}
		got := must(workflow.Retry(c.in))
		if got.Cause != c.cause || got.Motive != store.MotiveRetry {
			t.Errorf("%s: cause %q motif %q", c.name, got.Cause, got.Motive)
		}
	}
}

// A realisation split into several runs stays in the first realisation from one group to the next.
func TestSplitRealisationKeepsItsCause(t *testing.T) {
	arch := launched("specification", "running", "architecte", store.CauseChange)
	dev := workflow.Done(arch, workflow.Outcome{Status: "done", Section: "s", Steps: workflow.SplitFrom}, true)
	dev.State = "running"
	next := workflow.Done(dev, workflow.Outcome{Status: "done", Section: "s"}, true)
	if next.Agent != "developpeur" || next.Cause != store.CauseFirst || next.Motive != store.MotiveNormal {
		t.Fatalf("%+v", next)
	}
}
