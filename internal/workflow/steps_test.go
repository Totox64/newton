package workflow_test

import (
	"fmt"
	"slices"
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

// devWith is a ticket in front of the Développeur with total steps to do.
func devWith(total int) store.Ticket {
	t := tk("developpement", "running", "developpeur")
	t.StepsTotal = total
	return t
}

// The groups follow the table of the spec.
func TestStepGroups(t *testing.T) {
	for total, want := range map[int][]string{
		0: nil, 1: nil, 7: nil,
		8:  {"1-4", "5-8"},
		9:  {"1-3", "4-6", "7-9"},
		10: {"1-4", "5-7", "8-10"},
		12: {"1-4", "5-8", "9-12"},
		13: {"1-4", "5-7", "8-10", "11-13"},
		15: {"1-4", "5-8", "9-12", "13-15"},
	} {
		x := devWith(total)
		var got []string
		for range 10 {
			first, last, ok := workflow.StepGroup(x)
			if !ok {
				break
			}
			got = append(got, fmt.Sprintf("%d-%d", first, last))
			x = workflow.Done(x, done(""), false)
			if x.Agent != "developpeur" {
				break
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%d étapes : %v, attendu %v", total, got, want)
		}
	}
}

func TestIntermediateGroup(t *testing.T) {
	x := devWith(12)
	x.Returns, x.Retries, x.PRTitle = 2, 1, "ci: ancien"
	got := workflow.Done(x, workflow.Outcome{Status: "done", Section: "x", PRTitle: "feat: partiel"}, true)
	if got.Step != "developpement" || got.State != "idle" || got.Agent != "developpeur" || got.StepsDone != 4 || got.StepsTotal != 12 {
		t.Fatalf("%+v", got)
	}
	if got.Returns != 2 || got.Retries != 0 || got.PRTitle != "ci: ancien" {
		t.Fatalf("%+v", got)
	}
	// Only the title of the last group is kept.
	got.StepsDone, got.State = 8, "running"
	got = workflow.Done(got, workflow.Outcome{Status: "done", Section: "x", PRTitle: "feat: final"}, false)
	if got.Agent != "relecteur" || got.PRTitle != "feat: final" || got.StepsDone != 0 || got.StepsTotal != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestFailureKeepsTheGroup(t *testing.T) {
	x := devWith(12)
	x.StepsDone = 4
	x = workflow.Failed(workflow.Failed(x, "a"), "b")
	got, err := workflow.Retry(x)
	if err != nil || got.StepsDone != 4 || got.StepsTotal != 12 {
		t.Fatalf("%+v %v", got, err)
	}
}

// Once every step is done, no correction is ever split.
func TestCorrectionsAreNotSplit(t *testing.T) {
	x := devWith(8)
	for range 2 {
		x = workflow.Done(x, done(""), false)
		x.State = "running"
	}
	if x.Agent != "relecteur" {
		t.Fatalf("%+v", x)
	}
	recette := x
	recette.Agent, recette.Step, recette.State = "", "recette", "validation"
	sentBack, err := workflow.SendBack(recette, "c")
	if err != nil {
		t.Fatal(err)
	}
	tester := x
	tester.Agent, tester.Step = "testeur", "recette"
	for name, got := range map[string]store.Ticket{
		"relecteur": workflow.Done(x, done("retour"), false),
		"testeur":   workflow.Done(tester, done("retour"), false),
		"renvoi":    sentBack,
		"ci":        workflow.CIRed(x, "test", "journal", "abc"),
		"conflit":   workflow.Conflict(x, "conflit", "abc"),
	} {
		if _, _, ok := workflow.StepGroup(got); ok {
			t.Errorf("%s : correction découpée", name)
		}
	}
}

// A redone architecture replaces the count and starts from the first step.
func TestRedoneArchitectureReplacesTheSteps(t *testing.T) {
	x := tk("specification", "running", "architecte")
	x.StepsTotal, x.StepsDone = 12, 4
	for _, auto := range []bool{false, true} {
		for steps, want := range map[int]int{9: 9, 0: 0, -3: 0} {
			got := workflow.Done(x, workflow.Outcome{Status: "done", Section: "x", Steps: steps}, auto)
			if got.StepsTotal != want || got.StepsDone != 0 {
				t.Errorf("autonome %v, %d : %d %d", auto, steps, got.StepsTotal, got.StepsDone)
			}
		}
	}
}
