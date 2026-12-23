package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/runner"
)

func buildFake(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fakeclaude")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/fakeclaude").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	return bin
}

func TestRunWithFake(t *testing.T) {
	wd, rec := t.TempDir(), filepath.Join(t.TempDir(), "rec.json")
	script, _ := filepath.Abs("testdata/ok.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script)
	t.Setenv("FAKECLAUDE_RECORD", rec)
	s := spec
	s.Binary, s.WorkDir = buildFake(t), wd
	r, err := runner.Run(context.Background(), s)
	if err != nil || r.IsError || r.SessionID == "" {
		t.Fatal(r, err)
	}
	var got struct {
		Args []string
		Cwd  string
		Env  map[string]string
	}
	b, _ := os.ReadFile(rec)
	json.Unmarshal(b, &got)
	if got.Cwd != wd || got.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "tok" || got.Env["CLAUDE_CONFIG_DIR"] != "/data/subs/1" {
		t.Fatalf("%+v", got)
	}
	if len(got.Args) < 2 || got.Args[0] != "-p" || got.Args[1] != "--model" {
		t.Fatalf("%q", got.Args)
	}
}

// Review Focus 1 : code de sortie 1 avec un résultat lisible.
func TestRunNotLoggedIn(t *testing.T) {
	script, _ := filepath.Abs("testdata/not-logged-in.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script)
	t.Setenv("FAKECLAUDE_EXIT", "1")
	s := spec
	s.Binary, s.WorkDir = buildFake(t), t.TempDir()
	r, err := runner.Run(context.Background(), s)
	if err != nil || !r.IsError || !strings.Contains(r.Text, "Not logged in") {
		t.Fatal(r, err)
	}
}

func TestRunCrashWithoutResult(t *testing.T) {
	t.Setenv("FAKECLAUDE_EXIT", "3")
	t.Setenv("FAKECLAUDE_STDERR", "plantage du faux CLI")
	s := spec
	s.Binary, s.WorkDir = buildFake(t), t.TempDir()
	_, err := runner.Run(context.Background(), s)
	if !errors.Is(err, runner.ErrNoResult) || !strings.Contains(err.Error(), "plantage du faux CLI") {
		t.Fatal(err)
	}
}

func TestRunTimeout(t *testing.T) {
	t.Setenv("FAKECLAUDE_SLEEP_MS", "5000")
	s := spec
	s.Binary, s.WorkDir, s.Timeout = buildFake(t), t.TempDir(), 200*time.Millisecond
	start := time.Now()
	_, err := runner.Run(context.Background(), s)
	if !errors.Is(err, runner.ErrTimeout) || time.Since(start) > 2*time.Second {
		t.Fatal(err, time.Since(start))
	}
}

// La durée maximale glisse avec le temps d'attente dans la file de Newton : 300 ms + 400 ms d'attente = arrêt à 700 ms.
func TestRunTimeoutSlidesWithWaited(t *testing.T) {
	t.Setenv("FAKECLAUDE_SLEEP_MS", "5000")
	s := spec
	s.Binary, s.WorkDir, s.Timeout = buildFake(t), t.TempDir(), 300*time.Millisecond
	s.Waited = func() time.Duration { return 400 * time.Millisecond }
	start := time.Now()
	_, err := runner.Run(context.Background(), s)
	d := time.Since(start)
	if !errors.Is(err, runner.ErrTimeout) || d < 650*time.Millisecond || d > 3*time.Second {
		t.Fatal(err, d)
	}
}

// Une attente qui grandit pendant l'exécution repousse l'échéance ; sans attente l'arrêt reste à la durée maximale.
func TestRunTimeoutWaitedGrowsAndNilWaited(t *testing.T) {
	t.Setenv("FAKECLAUDE_SLEEP_MS", "5000")
	s := spec
	s.Binary, s.WorkDir, s.Timeout = buildFake(t), t.TempDir(), 300*time.Millisecond
	begin := time.Now()
	s.Waited = func() time.Duration { // attend depuis 100 ms, et attend encore
		if d := time.Since(begin) - 100*time.Millisecond; d > 0 && d < 500*time.Millisecond {
			return d
		}
		return 500 * time.Millisecond
	}
	start := time.Now()
	if _, err := runner.Run(context.Background(), s); !errors.Is(err, runner.ErrTimeout) || time.Since(start) < 700*time.Millisecond {
		t.Fatal(err, time.Since(start))
	}
	s.Waited = nil
	start = time.Now()
	if _, err := runner.Run(context.Background(), s); !errors.Is(err, runner.ErrTimeout) || time.Since(start) > 280*time.Millisecond+2*time.Second {
		t.Fatal(err, time.Since(start))
	}
}

// A Spec without a Timeout has no limit. Waited simulates two hours already elapsed, which any default limit
// would exceed.
func TestRunWithoutTimeoutHasNoLimit(t *testing.T) {
	script, _ := filepath.Abs("testdata/ok.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script)
	t.Setenv("FAKECLAUDE_SLEEP_MS", "500")
	s := spec
	s.Binary, s.WorkDir = buildFake(t), t.TempDir()
	s.Waited = func() time.Duration { return -2 * time.Hour }
	r, err := runner.Run(context.Background(), s)
	if err != nil || r.IsError || r.SessionID == "" {
		t.Fatal(r, err)
	}
}

func TestRunMissingBinary(t *testing.T) {
	s := spec
	s.Binary, s.WorkDir = "/nexiste/pas", t.TempDir()
	if _, err := runner.Run(context.Background(), s); err == nil {
		t.Fatal("erreur attendue")
	}
}

func TestRunFeedsPromptOnStdin(t *testing.T) {
	rec := filepath.Join(t.TempDir(), "rec.json")
	script, _ := filepath.Abs("testdata/ok.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script)
	t.Setenv("FAKECLAUDE_RECORD", rec)
	s := spec
	s.Binary, s.WorkDir, s.Prompt, s.Env = buildFake(t), t.TempDir(), "- consigne\nsur deux lignes", []string{"NEWTON_AGENT=analyste", "NEWTON_TICKET=7"}
	if _, err := runner.Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Stdin string
		Env   map[string]string
	}
	b, _ := os.ReadFile(rec)
	json.Unmarshal(b, &got)
	if got.Stdin != "- consigne\nsur deux lignes" || got.Env["NEWTON_AGENT"] != "analyste" || got.Env["NEWTON_TICKET"] != "7" {
		t.Fatalf("%+v", got)
	}
}

func TestFakeScriptPerAgentAndCall(t *testing.T) {
	dir, recs := t.TempDir(), t.TempDir()
	ok, _ := os.ReadFile("testdata/ok.jsonl")
	nl, _ := os.ReadFile("testdata/not-logged-in.jsonl")
	os.WriteFile(filepath.Join(dir, "relecteur.jsonl"), ok, 0o644)
	os.WriteFile(filepath.Join(dir, "relecteur.2.jsonl"), nl, 0o644)
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", dir)
	t.Setenv("FAKECLAUDE_RECORD_DIR", recs)
	s := spec
	s.Binary, s.WorkDir, s.Env = buildFake(t), t.TempDir(), []string{"NEWTON_AGENT=relecteur"}
	want := []bool{false, true, false} // 1er appel : défaut ; 2e : script numéroté ; 3e : défaut
	for i, isErr := range want {
		r, err := runner.Run(context.Background(), s)
		if err != nil || r.IsError != isErr {
			t.Fatalf("appel %d: %+v %v", i+1, r, err)
		}
	}
	if _, err := os.Stat(filepath.Join(recs, "relecteur.3.json")); err != nil {
		t.Fatal("enregistrement du 3e appel absent")
	}
}

// Un CLI tué par SIGKILL sans qu'on l'ait demandé (le système, par exemple) donne ErrKilled.
func TestRunKilledBySignal(t *testing.T) {
	t.Setenv("FAKECLAUDE_SELFKILL", "1")
	s := spec
	s.Binary, s.WorkDir = buildFake(t), t.TempDir()
	_, err := runner.Run(context.Background(), s)
	if !errors.Is(err, runner.ErrKilled) || errors.Is(err, runner.ErrTimeout) || errors.Is(err, runner.ErrCanceled) {
		t.Fatal(err)
	}
}

// Un délai dépassé reste ErrTimeout, et une annulation ErrCanceled, même si le CLI est tué par SIGKILL.
func TestRunTimeoutAndCancelAreNotKilled(t *testing.T) {
	t.Setenv("FAKECLAUDE_SLEEP_MS", "5000")
	s := spec
	s.Binary, s.WorkDir, s.Timeout = buildFake(t), t.TempDir(), 200*time.Millisecond
	if _, err := runner.Run(context.Background(), s); !errors.Is(err, runner.ErrTimeout) || errors.Is(err, runner.ErrKilled) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	s.Timeout = time.Minute
	if _, err := runner.Run(ctx, s); errors.Is(err, runner.ErrKilled) {
		t.Fatal(err)
	}
}

// La durée est celle que Newton mesure, du lancement du CLI à sa fin : le duration_ms annoncé, qui ne porte que sur
// le dernier tour, ne compte pas.
func TestRunMeasuresDuration(t *testing.T) {
	short := filepath.Join(t.TempDir(), "short.jsonl")
	os.WriteFile(short, []byte(`{"type":"result","is_error":false,"result":"ok","session_id":"s","duration_ms":10}`+"\n"), 0o644)
	ok, _ := filepath.Abs("testdata/ok.jsonl") // annonce 5672 ms
	t.Setenv("FAKECLAUDE_SLEEP_MS", "700")
	bin := buildFake(t)
	for _, script := range []string{short, ok} {
		t.Setenv("FAKECLAUDE_SCRIPT", script)
		s := spec
		s.Binary, s.WorkDir = bin, t.TempDir()
		start := time.Now()
		r, err := runner.Run(context.Background(), s)
		elapsed := time.Since(start).Milliseconds()
		if err != nil || r.DurationMS < 700 || r.DurationMS > elapsed {
			t.Fatalf("%s : durée %d, temps écoulé %d, %v", filepath.Base(script), r.DurationMS, elapsed, err)
		}
	}
}

// Une exécution coupée ou sans résultat garde sa durée réelle. Pour la durée maximale et l'annulation, l'échéance
// court depuis juste avant le lancement du CLI : les seuils laissent 100 ms pour ce lancement.
func TestRunMeasuresDurationWhenCut(t *testing.T) {
	bin := buildFake(t)
	newSpec := func(t *testing.T) runner.Spec {
		s := spec
		s.Binary, s.WorkDir = bin, t.TempDir()
		return s
	}
	check := func(t *testing.T, r runner.Result, err, want error, atLeast int64) {
		t.Helper()
		if !errors.Is(err, want) || r.DurationMS < atLeast {
			t.Fatalf("durée %d (au moins %d attendu), %v", r.DurationMS, atLeast, err)
		}
	}
	t.Run("durée maximale, attente dans la file comprise", func(t *testing.T) {
		t.Setenv("FAKECLAUDE_SLEEP_MS", "5000")
		s := newSpec(t)
		s.Timeout = 300 * time.Millisecond
		s.Waited = func() time.Duration { return 400 * time.Millisecond }
		r, err := runner.Run(context.Background(), s)
		check(t, r, err, runner.ErrTimeout, 600) // plus que la durée maximale seule : l'attente compte
	})
	t.Run("arrêt de Newton", func(t *testing.T) {
		t.Setenv("FAKECLAUDE_SLEEP_MS", "5000")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		time.AfterFunc(500*time.Millisecond, cancel)
		r, err := runner.Run(ctx, newSpec(t))
		check(t, r, err, runner.ErrCanceled, 400)
	})
	t.Run("sans résultat", func(t *testing.T) {
		t.Setenv("FAKECLAUDE_SLEEP_MS", "500")
		t.Setenv("FAKECLAUDE_EXIT", "3")
		r, err := runner.Run(context.Background(), newSpec(t))
		check(t, r, err, runner.ErrNoResult, 500)
	})
	t.Run("CLI tué", func(t *testing.T) {
		t.Setenv("FAKECLAUDE_SELFKILL", "1")
		r, err := runner.Run(context.Background(), newSpec(t))
		check(t, r, err, runner.ErrKilled, 1)
	})
}
