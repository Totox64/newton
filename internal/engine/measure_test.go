package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	t.Parallel()
	b := measuring(t, map[string]string{"analyste": "sleep 0.3 # bonjour"}, 0)
	b.happy()
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	runs, _ := b.s.RunsByTicket(tk.ID)
	if len(runs) == 0 {
		t.Fatal("aucune exécution")
	}
	got := waitMeasures(t, b.s, runs[0].ID, 1)
	m := got[0]
	if m.Command != "sleep 0.3 # bonjour" || m.RunID != runs[0].ID || m.TicketID != tk.ID || m.ProjectID != 1 {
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	b := newBench(t)
	path, err := b.e.SettingsFileForTest()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var v struct {
		Permissions struct{ Deny []string } `json:"permissions"`
		Env         map[string]string       `json:"env"`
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
	// The CLI accepts the timeout the hook writes in each Bash call only under this ceiling.
	if v.Env["BASH_MAX_TIMEOUT_MS"] != "7200000" {
		t.Fatalf("env : %v", v.Env)
	}
	if h.Type != "command" || h.Timeout != 86400 {
		t.Fatalf("%+v", h)
	}
	if !strings.HasSuffix(h.Command, " hook '"+b.e.MeasureSockForTest()+"'") {
		t.Fatalf("%s", h.Command)
	}
}

// Au démarrage, Recover purge les événements de plus de 90 jours et laisse tout le reste.
func TestRecoverPurgesOldEvents(t *testing.T) {
	t.Parallel()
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

// mesuresBench rend un banc dont l'agent « analyste » appelle sa fonction depuis Run, avec le socket de l'instance.
func mesuresBench(t *testing.T, inRun func(sock string, sp runner.Spec)) *bench {
	t.Helper()
	b := newBench(t)
	d := b.deps()
	d.Self = "/chemin/de/newton"
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		if agentOf(sp) == "analyste" {
			inRun(filepath.Join(b.runDir, "hook.sock"), sp)
		}
		return b.f.run(ctx, sp)
	}
	b.e = engine.New(d)
	t.Cleanup(b.e.CloseMeasureForTest)
	b.happy()
	return b
}

// Critères 15, 16, 19, 21 : l'exécution enregistrée lit ses données, seul le marqueur le plus intérieur compte,
// et rien n'est écrit (base, compteur de changements, usage, journal).
func TestMesuresReadsOnlyForInnermostRegisteredRun(t *testing.T) {
	t.Parallel()
	var b *bench
	type result struct {
		resp measure.Response
		err  error
	}
	got := map[string]result{}
	var before, after map[string][]string
	var chBefore, chAfter int64
	var evBefore, evAfter []store.Event
	var usBefore, usAfter []store.Usage
	var inRun string
	b = mesuresBench(t, func(sock string, sp runner.Spec) {
		inRun = sp.Mark
		before, _ = b.s.Snapshot()
		evBefore, _ = b.s.Events()
		usBefore, _ = b.s.UsageRows()
		chBefore, _ = b.s.Changes()
		for name, marker := range map[string]string{"propre": sp.Mark, "englobant": "autre-1," + sp.Mark, "interieur-inconnu": sp.Mark + ",inconnu-7", "inconnu": "inconnu-7", "vide": ""} {
			resp, err := measure.CallMesures(sock, measure.Request{Marker: marker, Args: []string{"executions", "--json"}}, 4*time.Second)
			got[name] = result{resp, err}
		}
		resp, err := measure.CallMesures(sock, measure.Request{Marker: sp.Mark, Args: []string{"journal", "--depuis", "hier"}}, 4*time.Second)
		got["erreur"] = result{resp, err}
		after, _ = b.s.Snapshot()
		evAfter, _ = b.s.Events()
		usAfter, _ = b.s.UsageRows()
		chAfter, _ = b.s.Changes()
	})
	b.ticket(t, "feature", "Filtre")
	b.drain()
	for _, name := range []string{"propre", "englobant"} {
		r := got[name]
		if r.err != nil || r.resp.Code != 0 || !strings.Contains(r.resp.Out, `"vue":"executions"`) || !strings.Contains(r.resp.Out, `"projet":1`) {
			t.Errorf("%s : %+v %v", name, r.resp, r.err)
		}
	}
	for _, name := range []string{"interieur-inconnu", "inconnu", "vide"} {
		r := got[name]
		if r.err != nil || r.resp.Code == 0 || r.resp.Out != "" || r.resp.Err == "" {
			t.Errorf("%s doit être refusé sans donnée : %+v %v", name, r.resp, r.err)
		}
	}
	if r := got["erreur"]; r.resp.Code == 0 || r.resp.Out != "" {
		t.Errorf("%+v", r.resp)
	}
	if fmt.Sprint(before) != fmt.Sprint(after) || chBefore != chAfter {
		t.Fatalf("la lecture a écrit : %d → %d", chBefore, chAfter)
	}
	if len(evBefore) != len(evAfter) || len(usBefore) != len(usAfter) {
		t.Fatalf("journal ou usage écrits : %d→%d, %d→%d", len(evBefore), len(evAfter), len(usBefore), len(usAfter))
	}
	// Une fois l'exécution terminée (unregister), son marqueur est refusé.
	if inRun == "" {
		t.Fatal("marqueur de l'exécution non capturé")
	}
	resp, err := measure.CallMesures(filepath.Join(b.runDir, "hook.sock"), measure.Request{Marker: inRun, Args: []string{"journal"}}, 4*time.Second)
	if err != nil || resp.Code == 0 || resp.Out != "" || resp.Err == "" {
		t.Fatalf("%+v %v", resp, err)
	}
}

// Le lanceur est écrit à l'ouverture du socket, exécutable, et la variable PATH des agents le met en tête.
func TestMesuresLauncherAndAgentPath(t *testing.T) {
	t.Parallel()
	var env []string
	b := mesuresBench(t, func(sock string, sp runner.Spec) { env = sp.Env })
	b.ticket(t, "feature", "Filtre")
	b.drain()
	launcher := filepath.Join(b.runDir, "bin", "newton")
	fi, err := os.Stat(launcher)
	if err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Fatalf("%v %v", fi, err)
	}
	body, _ := os.ReadFile(launcher)
	if !strings.Contains(string(body), "'/chemin/de/newton'") || !strings.Contains(string(body), "lire-mesures '"+filepath.Join(b.runDir, "hook.sock")+"'") {
		t.Fatalf("%s", body)
	}
	var path string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	if !strings.HasPrefix(path, filepath.Join(b.runDir, "bin")+":") {
		t.Fatalf("PATH = %q", path)
	}
}

// L'Éclaireur reçoit lui aussi le lanceur en tête de son PATH.
func TestMesuresScoutAgentPath(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	var env []string
	d := b.deps()
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		if agentOf(sp) == "eclaireur" {
			env = sp.Env
		}
		return b.f.run(ctx, sp)
	}
	b.e = engine.New(d)
	t.Cleanup(b.e.CloseMeasureForTest)
	b.sheetless()
	b.f.set("eclaireur", runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"done","section":"x"}`)})
	b.drain()
	found := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH="+filepath.Join(b.runDir, "bin")+":") {
			found = true
		}
	}
	if !found {
		t.Fatalf("%v", env)
	}
}
