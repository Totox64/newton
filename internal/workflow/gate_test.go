package workflow_test

import (
	"errors"
	"slices"
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

// mockupGate is a ticket waiting for the user to validate its spec and mockup.
func mockupGate() store.Ticket {
	t := tk("specification", "validation", "designer")
	t.TouchesUI = true
	return t
}

func TestMockupStop(t *testing.T) {
	if !workflow.AtMockupStop(mockupGate()) {
		t.Fatal("arrêt maquette non reconnu")
	}
	for name, x := range map[string]store.Ticket{
		"arrêt architecture":   tk("specification", "validation", ""),
		"designer au travail":  tk("specification", "running", "designer"),
		"question du designer": tk("specification", "question", "designer"),
		"recette":              tk("recette", "validation", ""),
	} {
		if workflow.AtMockupStop(x) {
			t.Errorf("%s pris pour l'arrêt maquette", name)
		}
	}
}

func TestHasDesigner(t *testing.T) {
	for _, c := range []struct {
		kind string
		ui   bool
		want bool
	}{{"feature", true, true}, {"feature", false, false}, {"bug", true, false}} {
		if got := workflow.HasDesigner(store.Ticket{Kind: c.kind, TouchesUI: c.ui}); got != c.want {
			t.Errorf("%s %v : %v", c.kind, c.ui, got)
		}
	}
}

func TestValidateAtEachStop(t *testing.T) {
	got, err := workflow.Validate(mockupGate())
	if err != nil || got.Step != "specification" || got.State != "idle" || got.Agent != "architecte" {
		t.Fatalf("arrêt maquette : %+v %v", got, err)
	}
	// A ticket already waiting for its architecture before the update has no agent: it goes to the Developer.
	old := tk("specification", "validation", "")
	old.TouchesUI = true
	if got, err = workflow.Validate(old); err != nil || got.Step != "developpement" || got.Agent != "developpeur" {
		t.Fatalf("arrêt architecture : %+v %v", got, err)
	}
}

func TestRequestChangeAtMockupStop(t *testing.T) {
	for _, c := range []struct {
		part, agent string
		stale       []string
	}{
		{"spec", "analyste", []string{"design", "architecture"}},
		{"design", "designer", []string{"architecture"}},
	} {
		got, stale, err := workflow.RequestChange(mockupGate(), c.part, " plus court ", true)
		if err != nil || got.Agent != c.agent || got.State != "idle" || got.Step != "specification" ||
			got.Cause != store.CauseChange || got.Feedback != "plus court" || !slices.Equal(stale, c.stale) {
			t.Errorf("%s : %+v %v %v", c.part, got, stale, err)
		}
	}
	got, _, err := workflow.RequestChange(mockupGate(), "architecture", "c", true)
	if !errors.Is(err, workflow.ErrNoArchitecture) || !workflow.AtMockupStop(got) {
		t.Fatalf("architecture : %+v %v", got, err)
	}
	if err.Error() != "L'architecture n'est pas encore écrite : demande une modification de la spec ou du design." {
		t.Fatal(err)
	}
	// The empty comment is refused first, with the same message as at the architecture stop.
	for _, part := range []string{"design", "architecture"} {
		if _, _, err := workflow.RequestChange(mockupGate(), part, "  ", true); err == nil || err.Error() != "le commentaire est obligatoire" {
			t.Errorf("%s sans commentaire : %v", part, err)
		}
	}
}
