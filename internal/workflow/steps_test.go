package workflow_test

import (
	"errors"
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
	x.Retries, x.PRTitle = 1, "ci: ancien"
	got := workflow.Done(x, workflow.Outcome{Status: "done", Section: "x", PRTitle: "feat: partiel"}, true)
	if got.Step != "developpement" || got.State != "idle" || got.Agent != "developpeur" || got.StepsDone != 4 || got.StepsTotal != 12 {
		t.Fatalf("%+v", got)
	}
	if got.Retries != 0 || got.PRTitle != "ci: ancien" {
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
		"ci":        workflow.CIRed(x, "journal", "abc"),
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

// stopAt is a « done » of the Développeur which gives the last step it did.
func stopAt(last int) workflow.Outcome {
	o := done("")
	o.LastStep = &last
	return o
}

// rangeOf writes the steps asked of the next first realisation run, "" for a correction or an unknown count.
func rangeOf(t store.Ticket) string {
	first, last, ok := workflow.StepRange(t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d-%d", first, last)
}

func TestStepRange(t *testing.T) {
	for total, want := range map[int]string{0: "", 1: "1-1", 7: "1-7", 8: "1-4", 12: "1-4"} {
		if got := rangeOf(devWith(total)); got != want {
			t.Errorf("%d étapes : %q, attendu %q", total, got, want)
		}
	}
}

func TestEarlyStopSharesTheStepsLeft(t *testing.T) {
	x := devWith(12)
	x.PRTitle = "ci: ancien"
	got := workflow.Done(x, stopAt(2), false)
	if got.Agent != "developpeur" || got.State != "idle" || got.StepsDone != 2 || got.StepsTotal != 12 || got.PRTitle != "ci: ancien" {
		t.Fatalf("%+v", got)
	}
	if r := rangeOf(got); r != "3-6" {
		t.Fatal(r)
	}
}

// Under SplitFrom, every step left is given to the next run, without the limit of a group.
func TestEarlyStopOfAShortArchitecture(t *testing.T) {
	x := workflow.Done(devWith(7), stopAt(2), false)
	if x.Agent != "developpeur" || x.StepsDone != 2 || rangeOf(x) != "3-7" {
		t.Fatalf("%+v %s", x, rangeOf(x))
	}
	if first, last, ok := workflow.StepGroup(x); !ok || first != 3 || last != 7 {
		t.Fatal(first, last, ok)
	}
	x = workflow.Done(x, stopAt(4), false)
	if x.Agent != "developpeur" || rangeOf(x) != "5-7" {
		t.Fatalf("%+v %s", x, rangeOf(x))
	}
	x = workflow.Done(x, stopAt(7), false)
	if x.Agent != "relecteur" || x.StepsTotal != 0 || x.StepsDone != 0 {
		t.Fatalf("%+v", x)
	}
}

func TestLastStep(t *testing.T) {
	x := devWith(12)
	x.StepsDone = 4 // the run was asked the steps 5 to 8
	if n, err := workflow.LastStep(x, done("")); err != nil || n != 8 {
		t.Fatal(n, err)
	}
	for _, n := range []int{5, 8} {
		if got, err := workflow.LastStep(x, stopAt(n)); err != nil || got != n {
			t.Error(n, got, err)
		}
	}
	for _, n := range []int{-1, 0, 4, 9, 12} {
		if _, err := workflow.LastStep(x, stopAt(n)); !errors.Is(err, workflow.ErrBadOutcome) {
			t.Error(n, err)
		}
	}
}

// A correction and a ticket whose count is unknown take one run, whatever number they return.
func TestLastStepIsIgnoredOutsideAFirstRealisation(t *testing.T) {
	x := devWith(0)
	if _, err := workflow.LastStep(x, stopAt(3)); err != nil {
		t.Fatal(err)
	}
	if got := workflow.Done(x, stopAt(3), false); got.Agent != "relecteur" {
		t.Fatalf("%+v", got)
	}
}

func TestFailureKeepsTheStepsOfAnEarlyStop(t *testing.T) {
	x := workflow.Done(devWith(7), stopAt(2), false)
	x = workflow.Failed(workflow.Failed(x, "a"), "b")
	got, err := workflow.Retry(x)
	if err != nil || rangeOf(got) != "3-7" {
		t.Fatalf("%+v %v", got, err)
	}
}
