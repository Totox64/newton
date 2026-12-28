package workflow_test

import (
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

// unsent is a ticket with a defect to be fixed which no Developer run received, holding everything a send back erases.
func unsent(step, agent, state string) store.Ticket {
	return store.Ticket{Step: step, Agent: agent, State: state, FindingsWaiting: true, Cause: store.CauseFirst,
		Retries: 1, Error: "erreur", CIFix: true, FixBase: "base", HeldAgent: "testeur", HeldCause: store.CauseTester,
		ReviewedSHA: "relu", TestedSHA: "teste", Feedback: "commentaire", FeedbackFrom: "recette"}
}

func TestTakeFindingsSendsToDeveloper(t *testing.T) {
	for _, c := range []struct{ step, agent, state string }{
		{"revue", "relecteur", "idle"},
		{"recette", "testeur", "idle"},
		{"recette", "", "validation"},
		{"integration", "", "idle"},
		// A ticket whose development is over, but whose agent is not the Developer.
		{"developpement", "relecteur", "idle"},
	} {
		in := unsent(c.step, c.agent, c.state)
		got, ok := workflow.TakeFindings(in)
		want := in
		want.Step, want.Agent, want.State = "developpement", "developpeur", "idle"
		want.Motive, want.Cause = store.MotiveNormal, store.CauseUser
		want.Retries, want.Error, want.CIFix, want.FixBase = 0, "", false, ""
		want.HeldAgent, want.HeldCause, want.ReviewedSHA, want.TestedSHA = "", "", "", ""
		if !ok || got != want {
			t.Errorf("%+v : %v %+v", c, ok, got)
		}
	}
}

func TestTakeFindingsLeavesTicket(t *testing.T) {
	cases := map[string]store.Ticket{
		"backlog":        unsent("backlog", "", "idle"),
		"specification":  unsent("specification", "architecte", "idle"),
		"spec à valider": unsent("specification", "", "validation"),
		"terminé":        unsent("termine", "", "idle"),
		"propositions":   unsent(store.StepPropositions, "", "idle"),
		"développeur":    unsent("developpement", "developpeur", "idle"),
		"en cours":       unsent("revue", "relecteur", "running"),
		"question":       unsent("revue", "relecteur", "question"),
		"arrêté":         unsent("recette", "testeur", "failed"),
		"CI à autoriser": unsent("revue", "relecteur", "cifiles"),
		"attente de CI":  unsent("integration", "", "ci"),
	}
	cancelled := unsent("recette", "testeur", "idle")
	cancelled.Archived = true
	cases["annulé"] = cancelled
	nothing := unsent("recette", "testeur", "idle")
	nothing.FindingsWaiting = false
	cases["rien en attente"] = nothing
	for name, in := range cases {
		if got, ok := workflow.TakeFindings(in); ok || got != in {
			t.Errorf("%s : %v %+v", name, ok, got)
		}
	}
}
