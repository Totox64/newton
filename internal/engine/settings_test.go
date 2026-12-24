package engine_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"newton/internal/engine"
)

func denyRules(t *testing.T, b []byte) []string {
	t.Helper()
	var v struct {
		Permissions struct{ Deny []string } `json:"permissions"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v.Permissions.Deny
}

func TestAgentSettingsDeniesNewtonData(t *testing.T) {
	t.Parallel()
	b, err := engine.AgentSettingsForTest("/srv/essai", "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	deny := denyRules(t, b)
	for _, want := range []string{"Read(//srv/essai/newton.db)", "Edit(//srv/essai/newton.db)", "Read(//srv/essai/newton.db-wal)",
		"Read(//srv/essai/subs/**)", "Edit(//srv/essai/subs/**)", "Read(//srv/essai/docker-config/**)",
		"Read(//home/u/.config/newton-essai/**)", "Read(//home/u/.local/share/newton/**)", "Edit(//home/u/.local/share/newton/**)"} {
		if !slices.Contains(deny, want) {
			t.Errorf("%s absent", want)
		}
	}
	// Les agents travaillent dans les worktrees et les pièces : rien ne doit les couvrir.
	for _, r := range deny {
		if strings.Contains(r, "worktrees") || strings.Contains(r, "pieces") || r == "Read(//srv/essai/**)" {
			t.Errorf("règle trop large : %s", r)
		}
	}
	// Instance réelle : son dossier n'est pas interdit en entier, seulement la base et les abonnements.
	real, _ := engine.AgentSettingsForTest("/home/u/.local/share/newton", "/home/u")
	if r := denyRules(t, real); slices.Contains(r, "Read(//home/u/.local/share/newton/**)") || !slices.Contains(r, "Read(//home/u/.local/share/newton/newton.db)") {
		t.Fatal(r)
	}
}

func TestRunGetsSettings(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.ticket(t, "feature", "Filtre")
	b.drain()
	sp := b.f.callsOf("analyste")[0]
	if sp.Settings == "" {
		t.Fatal("aucun fichier de réglages")
	}
	content, err := os.ReadFile(sp.Settings)
	if err != nil || !slices.Contains(denyRules(t, content), "Read(/"+b.data+"/newton.db)") {
		t.Fatal(string(content), err)
	}
	if fi, _ := os.Stat(sp.Settings); fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}
}

func TestAgentSettingsProtectsItself(t *testing.T) {
	t.Parallel()
	b, _ := engine.AgentSettingsForTest("/srv/essai", "/home/u")
	deny := denyRules(t, b)
	for _, want := range []string{"Read(//srv/essai/agent-settings.json)", "Edit(//srv/essai/agent-settings.json)"} {
		if !slices.Contains(deny, want) {
			t.Errorf("%s absent", want)
		}
	}
}

func TestSettingsFileRetriesAfterError(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	path := filepath.Join(b.data, "agent-settings.json")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.SettingsFileForTest(); err == nil {
		t.Fatal("erreur attendue")
	}
	os.Remove(path)
	got, err := b.e.SettingsFileForTest()
	if err != nil || got != path {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
