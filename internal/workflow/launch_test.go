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
		{"designer, point d'arrêt", workflow.Done(launched("specification", "running", "designer", store.CauseChange), done(""), false), store.CauseChange, asked},
		{"designer, autonome", workflow.Done(launched("specification", "running", "designer", store.CauseChange), done(""), true), store.CauseChange, normal},
		{"maquette validée", must(workflow.Validate(launched("specification", "validation", "designer", store.CauseChange))), store.CauseChange, normal},
		{"architecte, point d'arrêt", workflow.Done(launched("specification", "running", "architecte", store.CauseChange), done(""), false), store.CauseChange, asked},
		{"architecte, autonome", workflow.Done(launched("specification", "running", "architecte", store.CauseChange), done(""), true), store.CauseFirst, normal},
		{"spécification validée", must(workflow.Validate(launched("specification", "validation", "", store.CauseChange))), store.CauseFirst, normal},
		{"modification de la spec", changed("spec"), store.CauseChange, normal},
		{"modification du design", changed("design"), store.CauseChange, normal},
		{"modification de l'architecture", changed("architecture"), store.CauseChange, normal},
		{"développeur", workflow.Done(launched("developpement", "running", "developpeur", store.CauseCI), done(""), false), store.CauseCI, normal},
		{"relecteur ok", workflow.Done(launched("revue", "running", "relecteur", store.CauseTester), done("ok"), false), store.CauseTester, normal},
		{"testeur retour", workflow.Done(launched("recette", "running", "testeur", store.CauseConflict), done("retour"), false), store.CauseTester, normal},
		{"ci", workflow.CIRed(launched("integration", "ci", "", store.CauseFirst), "journal", "sha"), store.CauseCI, normal},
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

// However many returns came before, the ticket goes back with the cause of the last one.
func TestRepeatedReturnsKeepTheirCause(t *testing.T) {
	verdict := func(agent string) func(store.Ticket) store.Ticket {
		return func(x store.Ticket) store.Ticket {
			x.Step, x.Agent, x.State = workflow.StepOf(agent), agent, "running"
			return workflow.Done(x, done("retour"), false)
		}
	}
	for _, c := range []struct {
		name  string
		rule  func(store.Ticket) store.Ticket
		cause string
	}{
		{"testeur", verdict("testeur"), store.CauseTester},
		{"relecteur", verdict("relecteur"), store.CauseReviewer},
		{"ci", func(x store.Ticket) store.Ticket { return workflow.CIRed(x, "j", "sha") }, store.CauseCI},
		{"conflit", func(x store.Ticket) store.Ticket { return workflow.Conflict(x, "main", "sha") }, store.CauseConflict},
	} {
		x := launched("integration", "ci", "", store.CauseFirst)
		for range 4 {
			x = c.rule(x)
		}
		if x.State != "idle" || x.Agent != "developpeur" || x.Cause != c.cause {
			t.Errorf("%s: %+v", c.name, x)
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
