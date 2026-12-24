package engine_test

import (
	"encoding/json"
	"fmt"
	"newton/internal/engine"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/runner"
	"newton/internal/store"
)

// sheetless remet le projet du banc sans fiche de lancement (le banc en donne une par défaut).
func (b *bench) sheetless() { b.s.SetLaunch(1, "", "", ""); b.s.ResetLaunch(1) }

func TestScoutWritesSheet(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.sheetless()
	var dirs []string
	b.f.do("eclaireur", func(dir string) { dirs = append(dirs, dir) })
	b.f.set("eclaireur", runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"done","section":"## Démarrer\n\nmake run"}`)})
	b.drain()
	c := b.f.callsOf("eclaireur")
	if len(c) != 1 || c[0].Model != "haiku" || c[0].Token != "tok" {
		t.Fatalf("%d appels %+v", len(c), c)
	}
	if !strings.Contains(c[0].Prompt, "boutique") || !strings.Contains(c[0].Prompt, "fiche de lancement") {
		t.Fatal(c[0].Prompt)
	}
	if len(dirs) != 1 || !strings.Contains(dirs[0], "eclaireur") {
		t.Fatal(dirs)
	}
	if _, err := os.Stat(dirs[0]); err == nil {
		t.Fatal("worktree de l'Éclaireur resté")
	}
	if _, err := os.Stat(filepath.Join(dirs[0], "..")); err != nil {
		t.Fatal(err)
	}
	p, _ := b.s.Project(1)
	if p.LaunchState != "done" || p.LaunchSheet != "## Démarrer\n\nmake run" {
		t.Fatalf("%+v", p)
	}
	r, err := b.s.Run(1)
	if err != nil || r.TicketID != 0 || r.ProjectID != 1 || r.Agent != "eclaireur" || r.Status != "done" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestScoutQuestionGoesToSheet(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.sheetless()
	b.f.set("eclaireur", runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"question","question":"Quelle clé d'API Stripe ?"}`)})
	b.drain()
	p, _ := b.s.Project(1)
	if p.LaunchState != "done" || !strings.Contains(p.LaunchSheet, "## À demander") || !strings.Contains(p.LaunchSheet, "Stripe") {
		t.Fatalf("%+v", p)
	}
}

func TestScoutFailureRetriesOnceThenFails(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.sheetless()
	b.f.set("eclaireur", runner.Result{IsError: true, Text: "plantage"})
	b.drain()
	p, _ := b.s.Project(1)
	if p.LaunchState != "failed" || !strings.Contains(p.LaunchError, "plantage") || len(b.f.callsOf("eclaireur")) != 2 {
		t.Fatalf("%+v, %d appels", p, len(b.f.callsOf("eclaireur")))
	}
	// Échoué : il ne repart pas tout seul, seulement à la demande.
	b.drain()
	if n := len(b.f.callsOf("eclaireur")); n != 2 {
		t.Fatal("relancé sans demande", n)
	}
	b.f.set("eclaireur", out(""))
	if err := b.e.RedoLaunchSheet(1); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if p, _ := b.s.Project(1); p.LaunchState != "done" {
		t.Fatalf("%+v", p)
	}
}

// L'Éclaireur compte dans la limite des agents (store.DefaultMaxAgents) : avec un Éclaireur et plus de tickets
// candidats que de places, un seul tour lance exactement DefaultMaxAgents agents, dont l'Éclaireur.
func TestScoutCountsInAgentLimit(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.sheetless()
	b.happy()
	b.project(t, "second")
	release := b.f.hold()
	// Enregistré après les nettoyages de newBench, donc exécuté avant eux : le moteur a fini d'écrire dans le
	// dossier de données quand celui-ci est supprimé.
	t.Cleanup(func() { release(); b.e.Wait() })
	// 5 candidats pour 4 places derrière l'Éclaireur.
	for _, title := range []string{"a", "b", "c"} {
		b.ticket(t, "feature", title)
	}
	b.ticketOf(t, 2, "d")
	b.ticketOf(t, 2, "e")
	if n := b.e.Tick(t.Context()); n != store.DefaultMaxAgents {
		t.Fatalf("%d agents lancés, limite %d", n, store.DefaultMaxAgents)
	}
	waitCalls(t, b.f, store.DefaultMaxAgents)
	if n := len(b.f.callsOf("analyste")); n != store.DefaultMaxAgents-1 || len(b.f.callsOf("eclaireur")) != 1 {
		t.Fatalf("%d analystes, %d éclaireurs", n, len(b.f.callsOf("eclaireur")))
	}
}

func TestTesterUpdatesSheet(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.f.set("testeur", out(`,"verdict":"ok","launch_sheet":"## Démarrer\n\nPORT=20000 make run"`))
	b.ticket(t, "feature", "a")
	b.drain()
	if p, _ := b.s.Project(1); p.LaunchSheet != "## Démarrer\n\nPORT=20000 make run" {
		t.Fatalf("%+v", p)
	}
}

func TestPromptCarriesLaunchSheet(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetLaunch(1, "done", "FICHE-DE-LANCEMENT", "")
	b.s.SetProjectAutonomous(1, true)
	b.ticket(t, "feature", "a")
	b.drain()
	for _, agent := range []string{"developpeur", "testeur"} {
		if p := b.f.callsOf(agent)[0].Prompt; !strings.Contains(p, "# Fiche de lancement du projet") || !strings.Contains(p, "FICHE-DE-LANCEMENT") {
			t.Errorf("%s : fiche absente", agent)
		}
	}
	if strings.Contains(b.f.callsOf("analyste")[0].Prompt, "FICHE-DE-LANCEMENT") {
		t.Error("fiche donnée à l'Analyste")
	}
}

// waitCalls attend que le faux CLI ait reçu n lancements.
func waitCalls(t *testing.T, f *fake, n int) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if len(f.all()) >= n {
			return
		}
		sleepShort()
	}
	t.Fatalf("%d lancements au lieu de %d", len(f.all()), n)
}

func TestScoutHoldsPorts(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		b := newBench(t)
		b.sheetless()
		tk := b.ticket(t, "bug", "a")
		var env []string
		var held int
		var other int
		b.f.do("eclaireur", func(string) {
			held = b.e.HeldPortsForTest()
			other, _ = b.e.AllocPortsForTest(tk.ID)
		})
		res := runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"done","section":"x"}`)}
		if fail {
			res = runner.Result{IsError: true, Text: "plantage"}
		}
		b.f.set("eclaireur", res)
		b.drain()
		c := b.f.callsOf("eclaireur")
		if len(c) == 0 {
			t.Fatal("pas d'appel")
		}
		env = c[0].Env
		var a, z int
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "NEWTON_PORTS="); ok {
				fmt.Sscanf(v, "%d-%d", &a, &z)
			}
		}
		if a == 0 || z-a+1 != engine.PortSpan || a%engine.PortSpan != 0 {
			t.Fatalf("NEWTON_PORTS absent ou faux : %q", env)
		}
		if held != 1 || other == a {
			t.Errorf("plage non tenue : held=%d, ticket=%d, éclaireur=%d", held, other, a)
		}
		if n := b.e.HeldPortsForTest(); n != 0 {
			t.Errorf("plage non rendue (fail=%v) : %d", fail, n)
		}
	}
}

func TestTesterKeepsRunningLaunchState(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.f.do("testeur", func(string) { b.s.SetLaunch(1, "", "", ""); b.s.ClaimLaunch(1) })
	b.f.set("testeur", out(`,"verdict":"ok","launch_sheet":"## Démarrer\n\ncorrigée"`))
	b.ticket(t, "feature", "a")
	b.drain()
	p, _ := b.s.Project(1)
	if p.LaunchState != "running" || p.LaunchSheet != "## Démarrer\n\ncorrigée" {
		t.Fatalf("%+v", p)
	}
}
