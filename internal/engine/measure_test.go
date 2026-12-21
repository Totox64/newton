package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/measure"
	"newton/internal/runner"
	"newton/internal/store"
)

var (
	newtonBin  string
	newtonOnce sync.Once
	binDir     string
)

func TestMain(m *testing.M) {
	code := m.Run()
	if binDir != "" {
		os.RemoveAll(binDir)
	}
	os.Exit(code)
}

// newton compile l'exécutable, appelé par la ligne ajoutée devant les commandes (start-cmd).
func newton(t *testing.T) string {
	t.Helper()
	newtonOnce.Do(func() {
		dir, err := os.MkdirTemp("", "newton-bin")
		if err != nil {
			t.Fatal(err)
		}
		binDir = dir
		newtonBin = filepath.Join(dir, "newton")
		if out, err := exec.Command("go", "build", "-o", newtonBin, "newton/cmd/newton").CombinedOutput(); err != nil {
			t.Fatalf("%s", out)
		}
	})
	return newtonBin
}

// agentCommand joue ce que fait le CLI pour une commande Bash : le hook, puis l'exécution de la commande réécrite
// par sh. Rend la sortie du hook.
func agentCommand(t *testing.T, sock, mark, self, command string, pause time.Duration) string {
	t.Helper()
	in, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": command}})
	var out bytes.Buffer
	measure.Hook(bytes.NewReader(in), &out, sock, []string{"NEWTON_RUN=" + mark}, self)
	if out.Len() == 0 {
		exec.Command("sh", "-c", command).Run()
		return ""
	}
	var o struct {
		H struct {
			Updated struct{ Command string } `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &o); err != nil {
		t.Fatal(err)
	}
	time.Sleep(pause)
	exec.Command("sh", "-c", o.H.Updated.Command).Run()
	return out.String()
}

// measuring rend un banc dont les agents passent chacun par agentCommand pour les commandes données.
func measuring(t *testing.T, commands map[string]string, pause time.Duration) *bench {
	t.Helper()
	b := newBench(t)
	self := newton(t)
	d := b.deps()
	d.Self = self
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		if c, ok := commands[agentOf(sp)]; ok {
			agentCommand(t, filepath.Join(b.runDir, "hook.sock"), sp.Mark, self, c, pause)
		}
		return b.f.run(ctx, sp)
	}
	b.e = engine.New(d)
	t.Cleanup(b.e.CloseMeasureForTest)
	return b
}

func waitMeasures(t *testing.T, s *store.Store, run int64, n int) []store.CommandMeasure {
	t.Helper()
	var got []store.CommandMeasure
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got, _ = s.MeasuresByRun(run); len(got) >= n {
			return got
		}
	}
	t.Fatalf("mesures attendues : %d, reçues : %+v", n, got)
	return nil
}

// Critères 17, 18 : sans plafond, la mesure est enregistrée avec la commande d'origine, la durée seule.
func TestMeasureRecordedWithoutCap(t *testing.T) {
	b := measuring(t, map[string]string{"analyste": "echo bonjour; sleep 0.3"}, 0)
	b.happy()
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	runs, _ := b.s.RunsByTicket(tk.ID)
	if len(runs) == 0 {
		t.Fatal("aucune exécution")
	}
	got := waitMeasures(t, b.s, runs[0].ID, 1)
	m := got[0]
	if m.Command != "echo bonjour; sleep 0.3" || m.RunID != runs[0].ID || m.TicketID != tk.ID || m.ProjectID != 1 {
		t.Fatalf("%+v", m)
	}
	if m.DurationMS < 300 || m.DurationMS > 3000 {
		t.Fatalf("durée %d ms", m.DurationMS)
	}
	if m.PeakBytes != nil || m.CPUMS != nil || m.OOMKills != nil {
		t.Fatalf("sans plafond, ces valeurs sont inconnues : %+v", m)
	}
	if time.Since(m.StartedAt) > time.Minute || m.StartedAt.IsZero() {
		t.Fatal(m.StartedAt)
	}
	if b.e.PendingMeasuresForTest() != 0 {
		t.Fatal("jeton resté")
	}
}

// Critère 19 : l'Éclaireur n'a pas de ticket.
func TestMeasureScout(t *testing.T) {
	b := measuring(t, map[string]string{"eclaireur": "ls"}, 0)
	b.sheetless()
	b.f.set("eclaireur", runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"done","section":"x"}`)})
	b.drain()
	got := waitMeasures(t, b.s, 1, 1)
	if got[0].TicketID != 0 || got[0].ProjectID != 1 || got[0].Command != "ls" || got[0].RunID != 1 {
		t.Fatalf("%+v", got[0])
	}
}

// Critère 15 : une commande arrêtée par un signal a sa mesure.
func TestMeasureKilledBySignal(t *testing.T) {
	b := measuring(t, map[string]string{"analyste": "kill -TERM $$"}, 0)
	b.happy()
	b.ticket(t, "feature", "Filtre")
	b.drain()
	got := waitMeasures(t, b.s, 1, 1)
	if got[0].Command != "kill -TERM $$" {
		t.Fatalf("%+v", got[0])
	}
}

// Critère 13 : le temps passé entre le hook et le début de la commande ne compte pas.
func TestMeasureDurationExcludesHookTime(t *testing.T) {
	b := measuring(t, map[string]string{"analyste": "true"}, 700*time.Millisecond)
	b.happy()
	b.ticket(t, "feature", "Filtre")
	b.drain()
	got := waitMeasures(t, b.s, 1, 1)
	if got[0].DurationMS >= 500 {
		t.Fatalf("durée %d ms : l'attente du hook est comptée", got[0].DurationMS)
	}
}

// Un marqueur inconnu ne produit rien ; un jeton jamais démarré est oublié à la fin de l'exécution.
func TestMeasureUnknownMarkerAndForgottenToken(t *testing.T) {
	b := newBench(t)
	self := newton(t)
	d := b.deps()
	d.Self = self
	var tokenSeen bool
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		sock := filepath.Join(b.runDir, "hook.sock")
		in := `{"tool_name":"Bash","tool_input":{"command":"ls"}}`
		var out bytes.Buffer
		measure.Hook(strings.NewReader(in), &out, sock, []string{"NEWTON_RUN=inconnu-9"}, self)
		if out.Len() != 0 {
			t.Errorf("marqueur inconnu : %q", out.String())
		}
		// Le hook de l'exécution annonce la commande, mais la commande ne démarre jamais.
		measure.Hook(strings.NewReader(in), &out, sock, []string{"NEWTON_RUN=" + sp.Mark}, self)
		tokenSeen = out.Len() > 0 && b.e.PendingMeasuresForTest() == 1
		return b.f.run(ctx, sp)
	}
	b.e = engine.New(d)
	t.Cleanup(b.e.CloseMeasureForTest)
	b.happy()
	b.ticket(t, "feature", "Filtre")
	b.drain()
	if !tokenSeen {
		t.Fatal("le hook aurait dû rendre un jeton pour l'exécution connue")
	}
	if n := b.e.PendingMeasuresForTest(); n != 0 {
		t.Fatalf("%d jeton(s) restés après l'exécution", n)
	}
	if got, _ := b.s.MeasuresByRun(1); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// Critères 1 et 2 : les réglages gardent les interdictions et déclarent un seul hook Bash, au délai large.
func TestSettingsFileDeclaresBashHook(t *testing.T) {
	b := newBench(t)
	path, err := b.e.SettingsFileForTest()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var v struct {
		Permissions struct{ Deny []string } `json:"permissions"`
		Hooks       struct {
			PreToolUse []struct {
				Matcher string
				Hooks   []struct {
					Type, Command string
					Timeout       int
				}
			}
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	before, _ := engine.AgentSettingsForTest(b.data, home)
	if strings.Join(v.Permissions.Deny, "\n") != strings.Join(denyRules(t, before), "\n") {
		t.Fatal("les interdictions d'accès aux fichiers ont changé")
	}
	pre := v.Hooks.PreToolUse
	if len(pre) != 1 || pre[0].Matcher != "Bash" || len(pre[0].Hooks) != 1 {
		t.Fatalf("%+v", v.Hooks)
	}
	h := pre[0].Hooks[0]
	if h.Type != "command" || h.Timeout != 86400 {
		t.Fatalf("%+v", h)
	}
	if !strings.HasSuffix(h.Command, " hook '"+b.e.MeasureSockForTest()+"'") {
		t.Fatalf("%s", h.Command)
	}
}

// Au démarrage, Recover purge les événements de plus de 90 jours et laisse tout le reste.
func TestRecoverPurgesOldEvents(t *testing.T) {
	b := newBench(t)
	tk := b.ticket(t, "bug", "t")
	run, _ := b.s.StartRun(tk.ID, 1, "analyste", "opus")
	b.s.FinishRun(run.ID, "done", store.RunOutcome{})
	b.s.AskQuestion(tk.ID, run.ID, "Q ?")
	b.s.AddCommandMeasure(store.CommandMeasure{RunID: run.ID, Command: "ls", StartedAt: b.clock().Add(-200 * 24 * time.Hour)})
	b.s.AddReturn(tk.ID, "ci", 0)
	b.s.AddEvent(store.Event{At: b.clock().Add(-91 * 24 * time.Hour), Kind: store.EventEchec, Message: "vieux"})
	b.s.AddEvent(store.Event{At: b.clock().Add(-89 * 24 * time.Hour), Kind: store.EventEchec, Message: "récent"})
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	evs, _ := b.s.Events()
	if len(evs) != 1 || evs[0].Message != "récent" {
		t.Fatalf("%+v", evs)
	}
	if n, _ := b.s.RunQuestions(run.ID); n != 1 {
		t.Fatal("questions", n)
	}
	if ms, _ := b.s.MeasuresByRun(run.ID); len(ms) != 1 {
		t.Fatal(ms)
	}
	if rt, _ := b.s.Returns(tk.ID); len(rt) != 1 {
		t.Fatal(rt)
	}
	if rs, _ := b.s.RunsByTicket(tk.ID); len(rs) != 1 {
		t.Fatal(rs)
	}
}
