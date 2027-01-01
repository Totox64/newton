package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/workflow"
)

func question(session, text string) runner.Result {
	return runner.Result{SessionID: session, Structured: json.RawMessage(`{"status":"question","question":"` + text + `"}`)}
}

func TestAnswerResumesSameSession(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", question("s1", "15 minutes ?"), out(""))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if err := b.e.Answer(tk.ID, "  "); err == nil {
		t.Fatal("réponse vide acceptée")
	}
	if err := b.e.Answer(tk.ID, "oui, 15 minutes"); err != nil {
		t.Fatal(err)
	}
	if err := b.e.Answer(tk.ID, "encore"); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal(err)
	}
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "s1" || c[1].Prompt != "oui, 15 minutes" || c[1].Model != "fable" {
		t.Fatalf("%+v", c)
	}
	// L'agent suivant connaît la question et sa réponse.
	if p := b.f.callsOf("architecte")[0].Prompt; !strings.Contains(p, "15 minutes ?") || !strings.Contains(p, "oui, 15 minutes") {
		t.Fatal("échange absent de la consigne suivante")
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" {
		t.Fatalf("%+v", got)
	}
	if q, _ := b.s.OpenQuestions(tk.ID); len(q) != 0 {
		t.Fatal("question encore ouverte")
	}
}

func TestAnswerSurvivesFailedResume(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste",
		question("s1", "15 minutes ?"),
		runner.Result{IsError: true, Text: "erreur passagère"}, // la reprise échoue
		out("")) // la relance repart d'une session neuve
	tk := b.ticket(t, "feature", "A")
	b.drain()
	b.e.Answer(tk.ID, "oui, 15 minutes")
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 3 || c[2].Resume != "" || !strings.Contains(c[2].Prompt, "oui, 15 minutes") {
		t.Fatalf("la réponse est perdue : %d appels", len(c))
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" {
		t.Fatalf("%+v", got)
	}
}

func TestValidateBothGates(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if err := b.e.Validate(tk.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.e.Validate(tk.ID); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal(err)
	}
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.Step != "recette" || got.State != "validation" {
		t.Fatalf("%+v", got)
	}
	b.e.Validate(tk.ID)
	if got, _ := b.s.Ticket(tk.ID); got.Step != "integration" || got.State != "idle" {
		t.Fatalf("%+v", got)
	}
	if err := b.e.Validate(999); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestRequestChangeRedoesDownstream(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", out(`,"touches_ui":true`))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	b.validate(t, tk.ID) // mockup stop
	if err := b.e.RequestChange(tk.ID, "recette", "x"); !errors.Is(err, workflow.ErrBadPart) {
		t.Fatal(err)
	}
	if m, _ := b.s.Sections(tk.ID); len(m) != 3 {
		t.Fatalf("une demande refusée a effacé des parties : %v", m)
	}
	if err := b.e.RequestChange(tk.ID, "spec", "Ajoute le cas des remises."); err != nil {
		t.Fatal(err)
	}
	if m, _ := b.s.Sections(tk.ID); len(m) != 1 || m["spec"] == "" {
		t.Fatalf("parties en aval non effacées : %v", m)
	}
	b.drain()
	b.validate(t, tk.ID)
	c := b.f.callsOf("analyste")
	if len(c) != 2 || !strings.Contains(c[1].Prompt, "Ajoute le cas des remises.") || c[1].Resume != "" {
		t.Fatalf("%d appels", len(c))
	}
	if len(b.f.callsOf("designer")) != 2 || len(b.f.callsOf("architecte")) != 2 {
		t.Fatal("parties en aval non refaites")
	}
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "validation" || got.Feedback != "" {
		t.Fatalf("%+v", got)
	}
	// Le commentaire suit les agents qui refont les parties en aval, jusqu'à l'arrêt maquette où il tombe.
	if !strings.Contains(b.f.callsOf("designer")[1].Prompt, "Ajoute le cas des remises.") {
		t.Fatal("le commentaire ne suit pas les parties refaites")
	}
}

func TestSendBackGoesToDeveloper(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if err := b.e.SendBack(tk.ID, "trop tôt"); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal("renvoi accepté au premier point d'arrêt :", err)
	}
	b.e.Validate(tk.ID)
	b.drain()
	if err := b.e.SendBack(tk.ID, "le total est faux"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	c := b.f.callsOf("developpeur")
	if len(c) != 2 || !strings.Contains(c[1].Prompt, "le total est faux") {
		t.Fatalf("%d appels", len(c))
	}
	if got, _ := b.s.Ticket(tk.ID); got.Step != "recette" || got.State != "validation" {
		t.Fatalf("%+v", got)
	}
}

func TestRetryAfterFailure(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", runner.Result{IsError: true, Text: "x"}, runner.Result{IsError: true, Text: "x"}, out(""))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "failed" {
		t.Fatalf("%+v", got)
	}
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" || got.Error != "" {
		t.Fatalf("%+v", got)
	}
}

func TestPauseAndResume(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	b.e.SetPaused(tk.ID, true)
	b.drain()
	if len(b.f.all()) != 0 {
		t.Fatal("lancé en pause")
	}
	b.e.SetPaused(tk.ID, false)
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" {
		t.Fatalf("%+v", got)
	}
}

func TestTicketAutonomousModes(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if err := b.e.SetTicketAutonomous(tk.ID, "peut-être"); err == nil {
		t.Fatal("mode invalide accepté")
	}
	b.e.SetTicketAutonomous(tk.ID, "oui")
	b.drain() // le ticket en attente repart et va au bout
	if got, _ := b.s.Ticket(tk.ID); got.Step != "integration" {
		t.Fatalf("%+v", got)
	}
	b.e.SetTicketAutonomous(tk.ID, "non")
	if got, _ := b.s.Ticket(tk.ID); got.Autonomous == nil || *got.Autonomous {
		t.Fatal("mode « non » non enregistré")
	}
	b.e.SetTicketAutonomous(tk.ID, "projet")
	if got, _ := b.s.Ticket(tk.ID); got.Autonomous != nil {
		t.Fatal("surcharge non retirée")
	}
	if err := b.e.SetProjectAutonomous(1, true); err != nil {
		t.Fatal(err)
	}
	if p, _ := b.s.Project(1); !p.Autonomous {
		t.Fatal("mode du projet non enregistré")
	}
	if err := b.e.SetProjectAutonomous(99, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestMoveFirstChangesOrder(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	release := b.f.hold()
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	c := b.ticket(t, "feature", "C")
	if err := b.e.MoveFirst(c.ID); err != nil {
		t.Fatal(err)
	}
	b.e.Tick(context.Background())
	if got, _ := b.s.Ticket(c.ID); got.State != "running" {
		t.Fatal("le ticket passé en premier n'a pas démarré")
	}
	release()
	b.e.Wait()
}

// Review Focus 3 : annulation pendant une exécution.
func TestCancelDuringRun(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.hold()
	tk := b.ticket(t, "feature", "A")
	b.e.Tick(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for len(b.f.all()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("agent non démarré")
		}
		time.Sleep(5 * time.Millisecond)
	}
	wt := b.f.all()[0].WorkDir
	if err := b.e.Cancel(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	b.e.Wait()
	b.drain() // le nettoyage se fait en tâche de fond
	got, _ := b.s.Ticket(tk.ID)
	if !got.Archived || got.State == "running" {
		t.Fatalf("%+v", got)
	}
	if m, _ := b.s.Sections(tk.ID); len(m) != 0 {
		t.Fatal("fiche écrite après l'annulation")
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatal("worktree encore là")
	}
	if out, _ := exec.Command("git", "-C", filepath.Join(b.data, "repos", "boutique"), "branch", "--list", "newton/*").Output(); strings.TrimSpace(string(out)) != "" {
		t.Fatalf("branche encore là : %s", out)
	}
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].Status != "interrupted" {
		t.Fatalf("%+v", runs)
	}
	if n := b.e.Tick(context.Background()); n != 0 {
		t.Fatal("ticket annulé relancé")
	}
	for name, err := range map[string]error{
		"Validate": b.e.Validate(tk.ID), "Retry": b.e.Retry(tk.ID), "Answer": b.e.Answer(tk.ID, "x"),
		"SetPaused": b.e.SetPaused(tk.ID, true), "Cancel": b.e.Cancel(context.Background(), tk.ID),
	} {
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s accepté sur un ticket annulé : %v", name, err)
		}
	}
}

// Un agent qui finit normalement juste après l'annulation n'écrit rien non plus.
func TestCancelWinsOverLateResult(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	release := b.f.hold()
	tk := b.ticket(t, "feature", "A")
	b.e.Tick(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for len(b.f.all()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("agent non démarré")
		}
		time.Sleep(5 * time.Millisecond)
	}
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true }) // annulé, mais l'agent rend son résultat
	release()
	b.e.Wait()
	if m, _ := b.s.Sections(tk.ID); len(m) != 0 {
		t.Fatal("fiche écrite après l'annulation")
	}
}

func TestCancelIdleTicket(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	b.drain() // en attente de validation, worktree créé
	if err := b.e.Cancel(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if _, err := os.Stat(filepath.Join(b.data, "worktrees", "boutique", "1")); !os.IsNotExist(err) {
		t.Fatal("worktree encore là")
	}
	backlog := b.ticket(t, "feature", "B") // jamais démarré : pas de worktree à supprimer
	b.s.UpdateTicket(backlog.ID, func(x *store.Ticket) { x.Paused = true })
	if err := b.e.Cancel(context.Background(), backlog.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.s.Ticket(backlog.ID); !got.Archived {
		t.Fatal("ticket non archivé")
	}
}

func TestDoneTicketRefusesActions(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.ticket(t, "feature", "A") // a neighbour, so that a change of position shows
	tk := b.ticket(t, "feature", "B")
	actions := []struct {
		name string
		do   func() error
	}{
		{"pause", func() error { return b.e.SetPaused(tk.ID, true) }},
		{"resume", func() error { return b.e.SetPaused(tk.ID, false) }},
		{"autonomous oui", func() error { return b.e.SetTicketAutonomous(tk.ID, "oui") }},
		{"autonomous non", func() error { return b.e.SetTicketAutonomous(tk.ID, "non") }},
		{"autonomous projet", func() error { return b.e.SetTicketAutonomous(tk.ID, "projet") }},
		{"move first", func() error { return b.e.MoveFirst(tk.ID) }},
		{"cancel", func() error { return b.e.Cancel(context.Background(), tk.ID) }},
	}
	yes := true
	for _, start := range []struct {
		paused     bool
		autonomous *bool
	}{{true, &yes}, {false, nil}} {
		for _, a := range actions {
			before, err := b.s.UpdateTicket(tk.ID, func(x *store.Ticket) {
				x.Step, x.State, x.Archived, x.Paused, x.Autonomous = "termine", "idle", false, start.paused, start.autonomous
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := a.do(); !errors.Is(err, engine.ErrDone) {
				t.Errorf("%s (paused=%v) : erreur %v, voulu ErrDone", a.name, start.paused, err)
			}
			after, err := b.s.Ticket(tk.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(after, before) {
				t.Errorf("%s (paused=%v) : ticket modifié\n%+v\n%+v", a.name, start.paused, before, after)
			}
		}
	}
}
