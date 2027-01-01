package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"newton/internal/agents"
	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

func TestFullWorkflowWithGates(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "Filtre par date")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.Step != "specification" || got.State != "validation" || got.Branch != "newton/1-filtre-par-date" || got.Agent != "" {
		t.Fatalf("%+v", got)
	}
	if m, _ := b.s.Sections(tk.ID); m["spec"] != "PARTIE" || m["architecture"] != "PARTIE" || len(m) != 2 {
		t.Fatalf("%v", m)
	}
	// La validation elle-même est une action de l'utilisateur (tâche 7) : on la simule ici.
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "developpement", "idle", "developpeur" })
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.Step != "recette" || got.State != "validation" {
		t.Fatalf("%+v", got)
	}
	models := map[string]string{"analyste": "fable", "architecte": "opus", "developpeur": "sonnet", "relecteur": "opus", "testeur": "sonnet"}
	wt := filepath.Join(b.data, "worktrees", "boutique", "1")
	for agent, model := range models {
		c := b.f.callsOf(agent)
		if len(c) != 1 || c[0].Model != model || c[0].Schema != agents.Schema || c[0].WorkDir != wt || c[0].Token != "tok" {
			t.Fatalf("%s: %d appels %+v", agent, len(c), c)
		}
		if !slices.Contains(c[0].Env, "NEWTON_TICKET=1") || !slices.Equal(c[0].AddDirs, []string{b.e.PiecesDir(1)}) {
			t.Errorf("%s: %+v", agent, c[0])
		}
		def, _ := agents.Get(agent)
		if c[0].SystemPrompt != def.Prompt || !slices.Equal(c[0].Tools, def.Tools) {
			t.Errorf("%s: consignes ou outils d'un autre agent", agent)
		}
	}
	if len(b.f.callsOf("designer")) != 0 {
		t.Fatal("designer lancé sans interface")
	}
	if fi, err := os.Stat(b.e.PiecesDir(1)); err != nil || !fi.IsDir() {
		t.Fatal("dossier des pièces absent")
	}
	if _, err := os.Stat(filepath.Join(wt, "README.md")); err != nil {
		t.Fatal("worktree absent")
	}
	runs, _ := b.s.RunsByTicket(tk.ID)
	if len(runs) != 5 || runs[0].Status != "done" || runs[0].CostUSD != 0.01 || runs[0].OutputTokens != 20 {
		t.Fatalf("%+v", runs)
	}
	// Chaque agent reçoit la fiche écrite avant lui.
	if p := b.f.callsOf("developpeur")[0].Prompt; !strings.Contains(p, "Fiche — Spec") || !strings.Contains(p, "Fiche — Architecture") {
		t.Fatal("fiche absente de la consigne du développeur")
	}
}

func TestBugUsesOpusForTheAnalyst(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.ticket(t, "bug", "Total faux")
	b.drain()
	if c := b.f.callsOf("analyste"); len(c) != 1 || c[0].Model != "opus" {
		t.Fatalf("%+v", c)
	}
}

func TestDesignerWhenUI(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", out(`,"touches_ui":true`))
	tk := b.ticket(t, "feature", "Mode sombre")
	b.drain()
	if len(b.f.callsOf("designer")) != 1 {
		t.Fatal("designer non lancé")
	}
	if m, _ := b.s.Sections(tk.ID); m["design"] != "PARTIE" {
		t.Fatalf("%v", m)
	}
	if got, _ := b.s.Ticket(tk.ID); !got.TouchesUI || got.State != "validation" {
		t.Fatalf("%+v", got)
	}
}

// Review Focus 2 : bascule de mode pendant le parcours.
func TestAutonomousSkipsAndReleasesGates(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" {
		t.Fatal(got.State)
	}
	b.s.SetProjectAutonomous(1, true) // le projet passe en autonome : le ticket en attente repart
	b.drain()
	// Sans commit du faux Développeur, l'intégration s'arrête ensuite : seul compte ici le passage des points d'arrêt.
	if got, _ := b.s.Ticket(tk.ID); got.Step != "integration" {
		t.Fatalf("%+v", got)
	}
	// Surcharge « non » sur un ticket : il s'arrête au point d'arrêt malgré le projet autonome.
	no := false
	tk2 := b.ticket(t, "feature", "B")
	b.s.UpdateTicket(tk2.ID, func(x *store.Ticket) { x.Autonomous = &no })
	b.drain()
	if got, _ := b.s.Ticket(tk2.ID); got.Step != "specification" || got.State != "validation" {
		t.Fatalf("%+v", got)
	}
}

// Review Focus 4 : a review loop goes on until the user pauses or cancels the ticket.
func TestReviewLoopGoesOnUntilTheUserStopsIt(t *testing.T) {
	t.Parallel()
	for _, stop := range []string{"pause", "annulation"} {
		t.Run(stop, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			b.happy()
			b.s.SetProjectAutonomous(1, true)
			b.f.set("relecteur", out(`,"verdict":"retour"`)) // toujours un retour
			tk := b.ticket(t, "feature", "A")
			runs := 0
			b.f.do("developpeur", func(string) {
				if runs++; runs != 5 {
					return
				}
				if got, _ := b.s.Ticket(tk.ID); got.Error != "" {
					t.Errorf("%+v", got)
				}
				if stop == "pause" {
					if err := b.e.SetPaused(tk.ID, true); err != nil {
						t.Error(err)
					}
					return
				}
				// The context is already done: Cancel must not wait for the very run that calls it.
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				b.e.Cancel(ctx, tk.ID)
			})
			b.drain()
			got, _ := b.s.Ticket(tk.ID)
			if stop == "pause" && (!got.Paused || got.State == "failed") || stop == "annulation" && !got.Archived {
				t.Fatalf("%+v", got)
			}
			if n := len(b.f.callsOf("developpeur")); n != 5 {
				t.Fatal("développeur lancé", n, "fois")
			}
			// Le développeur reçoit la revue dans sa consigne.
			if !strings.Contains(b.f.callsOf("developpeur")[1].Prompt, "Fiche — Revue") {
				t.Fatal("consigne sans la revue")
			}
			if rs, _ := b.s.Returns(tk.ID); len(rs) < 4 {
				t.Fatalf("%+v", rs)
			}
		})
	}
}

func TestRetryOnceThenStop(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", runner.Result{IsError: true, Text: "erreur passagère"})
	tk := b.ticket(t, "feature", "A")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || got.Error != "erreur passagère" || len(b.f.callsOf("analyste")) != 2 {
		t.Fatalf("%+v, %d appels", got, len(b.f.callsOf("analyste")))
	}
	if m, _ := b.s.Sections(tk.ID); len(m) != 0 {
		t.Fatal("fiche écrite malgré l'échec")
	}
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 2 || runs[1].Status != "failed" || runs[1].Error != "erreur passagère" {
		t.Fatalf("%+v", runs)
	}
	// Un résultat invalide suit le même chemin.
	b2 := newBench(t)
	b2.happy()
	b2.f.set("relecteur", out("")) // pas de verdict
	b2.s.SetProjectAutonomous(1, true)
	tk2 := b2.ticket(t, "feature", "B")
	b2.drain()
	got2, _ := b2.s.Ticket(tk2.ID)
	if got2.State != "failed" || !strings.Contains(got2.Error, "résultat de l'agent invalide") {
		t.Fatalf("%+v", got2)
	}
	if m, _ := b2.s.Sections(tk2.ID); m["revue"] != "" {
		t.Fatal("revue écrite malgré le résultat invalide")
	}
}

func TestRunnerErrorFollowsRetryRule(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	e := engine.New(engine.Deps{Store: b.s, DataDir: b.data, Now: b.clock,
		Run: func(context.Context, runner.Spec) (runner.Result, error) { return runner.Result{}, runner.ErrTimeout }})
	tk := b.ticket(t, "feature", "A")
	for e.Tick(context.Background()) > 0 {
		e.Wait()
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "failed" || !strings.Contains(got.Error, "durée maximale") {
		t.Fatalf("%+v", got)
	}
}

// Review Focus 1 : quota atteint pendant une exécution.
func TestQuotaPauseAndResume(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	reset := b.clock().Add(time.Hour).Unix()
	b.f.set("analyste",
		runner.Result{IsError: true, SessionID: "s-quota", Text: "You've hit your session limit", Quota: &runner.Quota{Status: "rejected", ResetsAt: reset}},
		out(""))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "idle" || got.Retries != 0 || got.Error != "" {
		t.Fatalf("un quota atteint n'est pas un échec : %+v", got)
	}
	if sub, _ := b.s.Subscription(1); sub.ExhaustedUntil != reset {
		t.Fatalf("%+v", sub)
	}
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].Status != "quota" || runs[0].SessionID != "s-quota" {
		t.Fatalf("%+v", runs)
	}
	if n := b.e.Tick(context.Background()); n != 0 {
		t.Fatal("exécution lancée pendant la pause de quota")
	}
	b.advance(2 * time.Hour) // l'heure de réinitialisation est passée
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "s-quota" || !strings.Contains(c[1].Prompt, "Reprends") {
		t.Fatalf("%+v", c)
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" {
		t.Fatalf("%+v", got)
	}
	// Sans heure de réinitialisation connue : nouvelle tentative 15 minutes plus tard.
	b2 := newBench(t)
	b2.happy()
	b2.f.set("analyste", runner.Result{IsError: true, Text: "You've hit your weekly limit"})
	b2.ticket(t, "feature", "B")
	b2.drain()
	if sub, _ := b2.s.Subscription(1); sub.ExhaustedUntil != b2.clock().Add(15*time.Minute).Unix() {
		t.Fatalf("%+v", sub)
	}
}

func TestQuestionStopsTicket(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", runner.Result{SessionID: "s1", Structured: json.RawMessage(`{"status":"question","question":"15 minutes ?"}`)})
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "question" || got.Agent != "analyste" {
		t.Fatalf("%+v", got)
	}
	if q, _ := b.s.OpenQuestions(tk.ID); len(q) != 1 || q[0].Text != "15 minutes ?" {
		t.Fatalf("%+v", q)
	}
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].Status != "question" {
		t.Fatalf("%+v", runs)
	}
}

// Review Focus 5 : charge.
func TestSingleProjectFillsAgentLimit(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	for i := 0; i < 6; i++ {
		b.ticket(t, "feature", fmt.Sprintf("T%d", i))
	}
	release := b.f.hold()
	if n := b.e.Tick(context.Background()); n != 5 {
		t.Fatal("lancés :", n)
	}
	if n := b.e.Tick(context.Background()); n != 0 {
		t.Fatal("sixième agent lancé")
	}
	release()
	b.e.Wait()
	b.drain()
	if b.f.peak > 5 {
		t.Fatal("agents simultanés :", b.f.peak)
	}
	all, _ := b.s.ActiveTickets()
	for _, x := range all {
		if x.Step != "integration" {
			t.Fatalf("ticket resté en route : %+v", x)
		}
	}
}

// Critères 1 et 2 : jusqu'à 5 agents en même temps, jamais un sixième.
func TestUpToFiveAgentsNeverSix(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.project(t, "second")
	b.project(t, "troisieme")
	for i := 0; i < 3; i++ {
		b.ticketOf(t, 1, fmt.Sprintf("A%d", i))
		b.ticketOf(t, 2, fmt.Sprintf("B%d", i))
	}
	b.ticketOf(t, 3, "C0")
	release := b.f.hold()
	if n := b.e.Tick(context.Background()); n != 5 {
		t.Fatal("lancés :", n)
	}
	if n := b.e.Tick(context.Background()); n != 0 {
		t.Fatal("sixième agent lancé :", n)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); sleepShort() {
		b.f.mu.Lock()
		n := b.f.running
		b.f.mu.Unlock()
		if n == 5 {
			break
		}
	}
	release()
	b.e.Wait()
	if b.f.peak != 5 {
		t.Fatal("pic d'agents :", b.f.peak)
	}
}

func TestPausedTicketWaits(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true })
	b.drain()
	if len(b.f.all()) != 0 {
		t.Fatal("ticket en pause lancé")
	}
}

func TestNoSubscriptionStartsNothing(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s, _ := storetest.Open(filepath.Join(data, "newton.db"))
	defer s.Close()
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	e := engine.New(engine.Deps{Store: s, DataDir: data, Run: func(context.Context, runner.Spec) (runner.Result, error) {
		t.Error("ne doit pas lancer")
		return runner.Result{}, nil
	}})
	if n := e.Tick(context.Background()); n != 0 {
		t.Fatal(n)
	}
	if got, _ := s.Ticket(tk.ID); got.State != "idle" || got.Step != "backlog" {
		t.Fatalf("%+v", got)
	}
}

func TestShutdownMakesTicketIdle(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.hold()
	tk := b.ticket(t, "feature", "A")
	ctx, cancel := context.WithCancel(context.Background())
	b.e.Tick(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for len(b.f.all()) == 0 { // l'agent doit être en train de travailler
		if time.Now().After(deadline) {
			t.Fatal("agent non démarré")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	b.e.Wait()
	if got, _ := b.s.Ticket(tk.ID); got.State != "idle" || got.Retries != 0 || got.Error != "" {
		t.Fatalf("%+v", got)
	}
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].Status != "interrupted" {
		t.Fatalf("%+v", runs)
	}
}

// Un arrêt pendant la préparation git du ticket n'est pas un échec : la relance reste disponible.
func TestShutdownDuringPreparation(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b.e.Tick(ctx)
	b.e.Wait()
	if got, _ := b.s.Ticket(tk.ID); got.State != "idle" || got.Retries != 0 {
		t.Fatalf("%+v", got)
	}
	if len(b.f.all()) != 0 {
		t.Fatal("agent lancé malgré l'arrêt")
	}
}

func TestPanicIsContained(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	e := engine.New(engine.Deps{Store: b.s, DataDir: b.data, Now: b.clock,
		Run: func(context.Context, runner.Spec) (runner.Result, error) { panic("boum") }})
	tk := b.ticket(t, "feature", "A")
	e.Tick(context.Background())
	e.Wait()
	if got, _ := b.s.Ticket(tk.ID); got.State == "running" || !strings.Contains(got.Error, "erreur interne") {
		t.Fatalf("%+v", got)
	}
}

func TestGitFailureFollowsRetryRule(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	p, _ := b.s.CreateProject("fantome", "u", "main") // jamais cloné
	tk, _ := b.s.CreateTicket(p.ID, "bug", "t", "d")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "git") || got.Step != "backlog" {
		t.Fatalf("%+v", got)
	}
	if len(b.f.all()) != 0 {
		t.Fatal("CLI lancé malgré l'échec de git")
	}
}

func TestRunLoopStopsCleanly(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.ticket(t, "feature", "A")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.e.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if g, _ := b.s.Ticket(1); g.State == "validation" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("la boucle n'a pas fait avancer le ticket")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("la boucle ne s'arrête pas")
	}
}

func TestRecoverMakesTicketsIdle(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	tk := b.ticket(t, "feature", "A")
	b.s.Claim(tk.ID, "idle")
	b.s.StartRun(tk.ID, 1, "analyste", "fable")
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "idle" {
		t.Fatal(got.State)
	}
}

func TestSubscriptionTrial(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.s.SetExhaustedUntil(1, b.clock().Add(time.Hour).Unix())
	b.f.set("", runner.Result{Text: "OK", Quota: &runner.Quota{Status: "allowed", SevenDay: runner.Window{Utilization: 0.4, ResetsAt: 1798308000}}})
	r, err := b.e.TestSubscription(context.Background(), 1)
	if err != nil || r.Text != "OK" {
		t.Fatal(r, err)
	}
	sp := b.f.all()[0]
	if sp.Model != "haiku" || sp.Prompt != "Réponds seulement OK" || sp.Schema != "" || len(sp.Tools) != 0 || sp.Token != "tok" ||
		sp.ConfigDir != filepath.Join(b.data, "subs", "1") {
		t.Fatalf("%+v", sp)
	}
	if strings.HasPrefix(sp.WorkDir, filepath.Join(b.data, "worktrees")) || sp.WorkDir == "" {
		t.Fatalf("dossier de travail : %s", sp.WorkDir)
	}
	sub, _ := b.s.Subscription(1)
	if sub.SevenDayUtil != 0.4 || sub.SevenDayResetsAt != 1798308000 {
		t.Fatalf("%+v", sub)
	}
	// Un essai réussi prouve que le quota est de nouveau disponible.
	if sub.ExhaustedUntil != 0 {
		t.Fatalf("pause de quota non levée : %+v", sub)
	}
	if _, err := b.e.TestSubscription(context.Background(), 99); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestCheckModelAtLaunch(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	d := b.deps()
	d.ModelFor = func(agent, kind string) string { return "fable" }
	b.e = engine.New(d)
	tk := b.ticket(t, "feature", "Filtre")
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.Agent, x.Branch = "developpement", "developpeur", "" })
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "réservé à l'Analyste") || len(b.f.callsOf("developpeur")) != 0 {
		t.Fatalf("%+v, %d appels", got, len(b.f.callsOf("developpeur")))
	}
}

func TestAgentGetsUserPieces(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "Avec pièces")
	dir := b.e.UserPiecesDir(tk.ID)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "maquette.png"), []byte("x"), 0o444)
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) == 0 {
		t.Fatal("analyste non lancé")
	}
	if !strings.Contains(c[0].Prompt, "maquette.png") || !strings.Contains(c[0].Prompt, dir) {
		t.Fatal(c[0].Prompt)
	}
	ok := false
	for _, a := range c[0].AddDirs {
		if rel, err := filepath.Rel(a, dir); err == nil && !strings.HasPrefix(rel, "..") {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("dossier hors --add-dir : %v", c[0].AddDirs)
	}
}

// The mode chosen at creation is written with the ticket: the gates obey it from the very first launch.
func TestModeChosenAtCreationRulesTheGates(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	for _, c := range []struct {
		name        string
		project     bool
		ticket      *bool
		step, state string
	}{
		{"non sur un projet autonome", true, &no, "specification", "validation"},
		// Without a commit from the fake developer, integration stops afterwards: only passing the gates matters.
		{"oui sur un projet non autonome", false, &yes, "integration", ""},
	} {
		b := newBench(t)
		b.happy()
		b.s.SetProjectAutonomous(1, c.project)
		tk, err := b.s.CreateTicketWithMode(1, "feature", "A", "d", c.ticket)
		if err != nil {
			t.Fatal(err)
		}
		b.drain()
		got, _ := b.s.Ticket(tk.ID)
		if got.Step != c.step || (c.state != "" && got.State != c.state) {
			t.Errorf("%s : %+v", c.name, got)
		}
	}
}
