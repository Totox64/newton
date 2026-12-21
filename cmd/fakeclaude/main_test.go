package main_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/runner"
)

func build(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fakeclaude")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v : %s", err, out)
	}
	return bin
}

type call struct {
	out, errOut string
	code        int
}

func play(t *testing.T, bin, scenario, config string, args ...string) call {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "FAKECLAUDE_SCRIPT_DIR="+scenario, "FAKECLAUDE_RECORD_DIR="+scenario,
		"NEWTON_AGENT=analyste", "NEWTON_TICKET=7", "CLAUDE_CONFIG_DIR="+config)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	c := call{out: o.String(), errOut: e.String()}
	if x, ok := err.(*exec.ExitError); ok {
		c.code = x.ExitCode()
	}
	return c
}

// Critère 14 : coupure rejouée, transcript écrit au même endroit que le vrai CLI, fichier témoin consommé.
func TestQuotaCut(t *testing.T) {
	bin, scenario, config := build(t), t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(scenario, "analyste.jsonl"), []byte(`{"type":"result","is_error":false,"result":"ok","session_id":"normal"}`+"\n"), 0o644)
	os.WriteFile(filepath.Join(scenario, "coupure"), []byte("90"), 0o644)
	c := play(t, bin, scenario, config)
	res, err := runner.ParseStream(strings.NewReader(c.out))
	if err != nil {
		t.Fatal(err, c)
	}
	if !res.QuotaExhausted() || res.Quota == nil || res.Quota.Status != "rejected" {
		t.Fatalf("%+v", res)
	}
	if d := time.Until(time.Unix(res.Quota.ResetsAt, 0)); d < 60*time.Second || d > 95*time.Second {
		t.Fatalf("heure de réinitialisation à %s", d)
	}
	if res.SessionID != "essai-analyste-7-1" {
		t.Fatalf("session %q", res.SessionID)
	}
	matches, _ := filepath.Glob(filepath.Join(config, "projects", "*", res.SessionID+".jsonl"))
	if len(matches) != 1 {
		t.Fatal("transcript absent", config)
	}
	if _, err := os.Stat(filepath.Join(scenario, "coupure")); err == nil {
		t.Fatal("coupure non consommée")
	}
	// Sans le témoin, le comportement est celui d'avant (critère 17).
	c = play(t, bin, scenario, config)
	if res, err := runner.ParseStream(strings.NewReader(c.out)); err != nil || res.QuotaExhausted() || res.SessionID != "normal" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestQuotaCutDefaultDelay(t *testing.T) {
	bin, scenario, config := build(t), t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(scenario, "coupure"), nil, 0o644)
	res, err := runner.ParseStream(strings.NewReader(play(t, bin, scenario, config).out))
	if err != nil || res.Quota == nil {
		t.Fatal(err)
	}
	if d := time.Until(time.Unix(res.Quota.ResetsAt, 0)); d < 100*time.Second || d > 125*time.Second {
		t.Fatal(d)
	}
}

// Pas de coupure pour l'Éclaireur ni sans ticket.
func TestQuotaCutOnlyForTickets(t *testing.T) {
	bin, scenario, config := build(t), t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(scenario, "coupure"), nil, 0o644)
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "FAKECLAUDE_SCRIPT_DIR="+scenario, "NEWTON_AGENT=eclaireur", "CLAUDE_CONFIG_DIR="+config)
	cmd.Run()
	if _, err := os.Stat(filepath.Join(scenario, "coupure")); err != nil {
		t.Fatal("l'Éclaireur a consommé la coupure")
	}
}

func TestRefusedResume(t *testing.T) {
	bin, scenario, config := build(t), t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(scenario, "refus"), nil, 0o644)
	os.WriteFile(filepath.Join(scenario, "analyste.jsonl"), nil, 0o644)
	// Sans --allow-account-switch : aucun refus.
	if c := play(t, bin, scenario, config, "--resume", "x"); c.code != 0 {
		t.Fatalf("%+v", c)
	}
	if _, err := os.Stat(filepath.Join(scenario, "refus")); err != nil {
		t.Fatal("refus consommé à tort")
	}
	c := play(t, bin, scenario, config, "--resume", "/chemin/s.jsonl", "--allow-account-switch")
	if c.code != 1 || !strings.Contains(c.errOut, "No conversation found with session ID") || c.out != "" {
		t.Fatalf("%+v", c)
	}
	if _, err := os.Stat(filepath.Join(scenario, "refus")); err == nil {
		t.Fatal("refus non consommé")
	}
}
