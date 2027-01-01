package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"newton/internal/runner"
	"newton/internal/store"
)

// splitBench is an autonomous bench whose Architect counts steps, with one ticket.
func splitBench(t *testing.T, steps int) (*bench, store.Ticket) {
	t.Helper()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.f.set("architecte", out(fmt.Sprintf(`,"steps":%d`, steps)))
	return b, b.ticket(t, "feature", "Filtre")
}

// devRuns ticks until the Développeur has been launched n times and the last of these runs is over.
func (b *bench) devRuns(t *testing.T, n int) {
	t.Helper()
	for i := 0; len(b.f.callsOf("developpeur")) < n; i++ {
		if b.e.Tick(context.Background()) == 0 || i > 100 {
			t.Fatal("exécutions du Développeur :", len(b.f.callsOf("developpeur")))
		}
		b.e.Wait()
	}
}

// devGroups checks that the Développeur ran once per wanted group, each time in a new session.
func devGroups(t *testing.T, b *bench, want ...string) {
	t.Helper()
	calls := b.f.callsOf("developpeur")
	if len(calls) != len(want) {
		t.Fatalf("%d exécutions du Développeur, %d attendues", len(calls), len(want))
	}
	for i, c := range calls {
		if c.Resume != "" || !strings.Contains(c.Prompt, "Réalise seulement les étapes "+want[i]) {
			t.Errorf("exécution %d, reprise %q, « %s » attendu :\n%s", i+1, c.Resume, want[i], c.Prompt)
		}
	}
}

// stepsAsked is devGroups for an architecture under 8 steps, whose first run has no step section: "" in want.
func stepsAsked(t *testing.T, b *bench, want ...string) {
	t.Helper()
	calls := b.f.callsOf("developpeur")
	if len(calls) != len(want) {
		t.Fatalf("%d exécutions du Développeur, %d attendues", len(calls), len(want))
	}
	for i, c := range calls {
		ok := strings.Contains(c.Prompt, "Réalise seulement les étapes "+want[i])
		if want[i] == "" {
			ok = !strings.Contains(c.Prompt, "Étapes de cette exécution")
		}
		if c.Resume != "" || !ok {
			t.Errorf("exécution %d, reprise %q, « %s » attendu :\n%s", i+1, c.Resume, want[i], c.Prompt)
		}
	}
}

// failedRun is a run that ends with an error.
var failedRun = runner.Result{IsError: true, Text: "plantage"}

func TestLongArchitectureTakesSeveralRuns(t *testing.T) {
	t.Parallel()
	b, tk := splitBench(t, 12)
	b.f.set("developpeur", out(`,"pr_title":"feat: un"`), out(`,"pr_title":"feat: deux"`), out(`,"pr_title":"feat: trois"`))
	b.drain()
	devGroups(t, b, "1 à 4 sur 12", "5 à 8 sur 12", "9 à 12 sur 12")
	var order []string
	for _, c := range b.f.all() {
		order = append(order, agentOf(c))
	}
	if got := strings.Join(order, " "); !strings.Contains(got, "architecte developpeur developpeur developpeur relecteur testeur") {
		t.Fatal(got)
	}
	review := b.f.callsOf("relecteur")
	if len(review) != 1 || strings.Contains(review[0].Prompt, "Revue après correction") || strings.Contains(review[0].Prompt, "Étapes de cette exécution") {
		t.Fatal(len(review))
	}
	got, _ := b.s.Ticket(tk.ID)
	if got.PRTitle != "feat: trois" || got.StepsTotal != 0 || got.StepsDone != 0 {
		t.Fatalf("%+v", got)
	}
	// Neither a return nor a restart.
	if r, _ := b.s.Returns(tk.ID); len(r) != 0 {
		t.Fatalf("%+v", r)
	}
	if e := eventsOf(t, b.s, store.EventRelance); len(e) != 0 {
		t.Fatalf("%+v", e)
	}
}

func TestShortArchitectureTakesOneRun(t *testing.T) {
	t.Parallel()
	for _, steps := range []int{0, 7} {
		b, _ := splitBench(t, steps)
		b.drain()
		calls := b.f.callsOf("developpeur")
		if len(calls) != 1 || strings.Contains(calls[0].Prompt, "Étapes de cette exécution") || len(b.f.callsOf("relecteur")) != 1 {
			t.Errorf("%d étapes : %d exécutions", steps, len(calls))
		}
	}
}

func TestLastArchitectureGivesTheSteps(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("architecte", out(`,"steps":12`), out(`,"steps":8`))
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	if err := b.e.RequestChange(tk.ID, "architecture", "plus court"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	b.s.SetProjectAutonomous(1, true)
	b.drain()
	devGroups(t, b, "1 à 4 sur 8", "5 à 8 sur 8")
}

func TestBetweenGroupsTheTicketWaitsItsTurn(t *testing.T) {
	t.Parallel()
	b, tk := splitBench(t, 8)
	b.devRuns(t, 1)
	got, _ := b.s.Ticket(tk.ID)
	if got.Step != "developpement" || got.State != "idle" || got.StepsDone != 4 {
		t.Fatalf("%+v", got)
	}
	if err := b.e.SetPaused(tk.ID, true); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if n := len(b.f.callsOf("developpeur")); n != 1 || len(b.f.callsOf("relecteur")) != 0 {
		t.Fatal("reparti malgré la pause :", n)
	}
}

func TestFailedGroupIsRestarted(t *testing.T) {
	t.Parallel()
	b, tk := splitBench(t, 12)
	b.f.set("developpeur", out(""), failedRun, failedRun, out(""))
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || got.StepsDone != 4 || len(eventsOf(t, b.s, store.EventRelance)) != 1 {
		t.Fatalf("%+v", got)
	}
	devGroups(t, b, "1 à 4 sur 12", "5 à 8 sur 12", "5 à 8 sur 12")
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	devGroups(t, b, "1 à 4 sur 12", "5 à 8 sur 12", "5 à 8 sur 12", "5 à 8 sur 12", "9 à 12 sur 12")
}

// Each group gets its own automatic restart.
func TestEachGroupGetsItsRestart(t *testing.T) {
	t.Parallel()
	b, tk := splitBench(t, 8)
	b.f.set("developpeur", failedRun, out(""), failedRun, out(""))
	b.drain()
	devGroups(t, b, "1 à 4 sur 8", "1 à 4 sur 8", "5 à 8 sur 8", "5 à 8 sur 8")
	if got, _ := b.s.Ticket(tk.ID); got.Step == "developpement" || len(b.f.callsOf("relecteur")) != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestQuestionKeepsItsGroup(t *testing.T) {
	t.Parallel()
	b, tk := splitBench(t, 12)
	question := out("")
	question.Structured = json.RawMessage(`{"status":"question","question":"Lequel ?"}`)
	b.f.set("developpeur", out(""), question, out(""))
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "question" || got.StepsDone != 4 {
		t.Fatalf("%+v", got)
	}
	if err := b.e.Answer(tk.ID, "Le premier"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	calls := b.f.callsOf("developpeur")
	if len(calls) != 4 || calls[2].Resume != "s" || calls[2].Prompt != "Le premier" {
		t.Fatalf("%d exécutions", len(calls))
	}
	if calls[3].Resume != "" || !strings.Contains(calls[3].Prompt, "étapes 9 à 12 sur 12") {
		t.Fatal(calls[3].Resume, calls[3].Prompt)
	}
}

func TestCIFilesStopAfterTheLastGroup(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	b, tk := splitBench(t, 8)
	runs := 0
	b.f.do("developpeur", func(dir string) {
		if runs++; runs == 1 {
			commitFile(t, dir, ".github/workflows/ci.yml", "v1\n")
		}
	})
	b.drain()
	devGroups(t, b, "1 à 4 sur 8", "5 à 8 sur 8")
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "cifiles" || len(b.f.callsOf("relecteur")) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestSplitSheetIsOnePass(t *testing.T) {
	t.Parallel()
	b, tk := splitBench(t, 12)
	b.f.set("developpeur", runner_ok("DEV-1-4"), runner_ok("DEV-1-8"), runner_ok("DEV-1-12"), runner_ok("CORRECTION"))
	b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	b.devRuns(t, 1)
	if m, _ := b.s.Sections(tk.ID); m["developpement"] != "DEV-1-4" {
		t.Fatal(m["developpement"])
	}
	b.drain()
	passes, _ := b.s.Passes(tk.ID)
	if p := passes["developpement"]; len(p) != 2 || p[0].Content != "DEV-1-12" || p[1].Content != "CORRECTION" {
		t.Fatalf("%+v", p)
	}
	calls := b.f.callsOf("developpeur")
	if len(calls) != 4 {
		t.Fatal("exécutions :", len(calls))
	}
	if p := calls[3].Prompt; !strings.Contains(p, "Ce sera la passe 2 de ta partie") || strings.Contains(p, "Étapes de cette exécution") {
		t.Fatal(p)
	}
}

// Seven steps stopped after the second one: the run which follows gets every step left.
func TestEarlyStopTakesAnotherRun(t *testing.T) {
	t.Parallel()
	b, tk := splitBench(t, 7)
	b.f.set("developpeur", out(`,"last_step":2`), out(`,"last_step":7,"pr_title":"feat: fin"`))
	b.devRuns(t, 1)
	if got, _ := b.s.Ticket(tk.ID); got.Step != "developpement" || got.State != "idle" || got.StepsDone != 2 {
		t.Fatalf("%+v", got)
	}
	b.drain()
	calls := b.f.callsOf("developpeur")
	if len(calls) != 2 || calls[1].Resume != "" {
		t.Fatal("exécutions :", len(calls))
	}
	for _, s := range []string{"Réalise seulement les étapes 3 à 7 sur 7", "Étapes déjà faites : étapes 1 à 2"} {
		if !strings.Contains(calls[1].Prompt, s) {
			t.Errorf("%q absent :\n%s", s, calls[1].Prompt)
		}
	}
	passes, _ := b.s.Passes(tk.ID)
	if p := passes["developpement"]; len(p) != 1 {
		t.Fatalf("%+v", p)
	}
	if len(b.f.callsOf("relecteur")) != 1 || len(eventsOf(t, b.s, store.EventRelance)) != 0 {
		t.Fatal("un seul Relecteur et aucune relance attendus")
	}
	if r, _ := b.s.Returns(tk.ID); len(r) != 0 {
		t.Fatalf("%+v", r)
	}
	if got, _ := b.s.Ticket(tk.ID); got.PRTitle != "feat: fin" {
		t.Fatalf("%+v", got)
	}
}

// A number outside the steps asked fails the run: the steps done do not move and the restart gets the same ones.
func TestLastStepOutsideTheStepsAskedFails(t *testing.T) {
	t.Parallel()
	b, tk := splitBench(t, 12)
	b.f.set("developpeur", out(`,"last_step":2`), out(`,"last_step":2`), out(`,"last_step":7`))
	b.devRuns(t, 3)
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || got.StepsDone != 2 || !strings.Contains(got.Error, "dernière étape 7") {
		t.Fatalf("%+v", got)
	}
	devGroups(t, b, "1 à 4 sur 12", "3 à 6 sur 12", "3 à 6 sur 12")
}

func TestFailureAfterAnEarlyStopKeepsTheSteps(t *testing.T) {
	t.Parallel()
	b, _ := splitBench(t, 7)
	b.f.set("developpeur", out(`,"last_step":2`), failedRun, out(""))
	b.drain()
	stepsAsked(t, b, "", "3 à 7 sur 7", "3 à 7 sur 7")
}

func TestCIFilesStopAfterTheLastStepOnly(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	for _, steps := range []int{7, 12} {
		b, tk := splitBench(t, steps)
		b.f.set("developpeur", out(`,"last_step":2`), out(""))
		runs := 0
		b.f.do("developpeur", func(dir string) {
			if runs++; runs == 1 {
				commitFile(t, dir, ".github/workflows/ci.yml", "v1\n")
			}
		})
		b.devRuns(t, 1)
		if got, _ := b.s.Ticket(tk.ID); got.State != "idle" || got.StepsDone != 2 {
			t.Fatalf("%d étapes, après le premier arrêt : %+v", steps, got)
		}
		b.drain()
		if got, _ := b.s.Ticket(tk.ID); got.State != "cifiles" || len(b.f.callsOf("relecteur")) != 0 {
			t.Fatalf("%d étapes : %+v", steps, got)
		}
	}
}
