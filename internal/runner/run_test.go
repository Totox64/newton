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
	if len(got.Args) < 2 || got.Args[0] != "-p" || got.Args[1] != "consigne" {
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

func TestRunMissingBinary(t *testing.T) {
	s := spec
	s.Binary, s.WorkDir = "/nexiste/pas", t.TempDir()
	if _, err := runner.Run(context.Background(), s); err == nil {
		t.Fatal("erreur attendue")
	}
}
