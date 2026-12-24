package main

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"newton/internal/config"
)

type recorded struct {
	Args []string          `json:"args"`
	Env  map[string]string `json:"env"`
}

// switchBench lance l'instance de test avec le vrai faux exécutable, pose les fichiers témoins et crée un ticket.
func switchBench(t *testing.T, witnesses map[string]string, weights url.Values) (base, data string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", "")
	t.Setenv("FAKECLAUDE_RECORD_DIR", "")
	base, _ = start(t, config.Config{Test: true, TempData: true, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t), GhBin: "gh-absent"})
	entries, _ := os.ReadDir(tmp)
	if len(entries) != 1 {
		t.Fatal(entries)
	}
	data = filepath.Join(tmp, entries[0].Name())
	for name, content := range witnesses {
		if err := os.WriteFile(filepath.Join(data, "scenario", name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	post(t, base, "/projets", url.Values{"name": {"boutique"}, "remote_url": {remote(t)}})
	if weights != nil {
		post(t, base, "/projets/1/poids", weights)
	}
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Livre"}, "description": {"d"}})
	return base, data
}

// waitCall attend l'enregistrement du n-ième appel de l'analyste.
func waitCall(t *testing.T, data string, n int) recorded {
	t.Helper()
	path := filepath.Join(data, "scenario", "appels", "analyste."+string(rune('0'+n))+".json")
	deadline := time.Now().Add(40 * time.Second)
	for {
		if b, err := os.ReadFile(path); err == nil {
			var r recorded
			if json.Unmarshal(b, &r) == nil {
				return r
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("appel %d de l'analyste jamais enregistré", n)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func argAfter(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// Critères 15 et 18 : coupure sur « essai », reprise aussitôt sur « essai 2 » par le chemin du transcript.
func TestInstanceSwitchesSubscription(t *testing.T) {
	// Not parallel: switchBench changes the environment of the process.
	_, data := switchBench(t, map[string]string{"coupure": "300"}, nil)
	first := waitCall(t, data, 1)
	second := waitCall(t, data, 2)
	if first.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "faux" || second.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "faux-2" ||
		!strings.HasSuffix(second.Env["CLAUDE_CONFIG_DIR"], filepath.Join("subs", "2")) {
		t.Fatalf("%+v\n%+v", first, second)
	}
	path := argAfter(second.Args, "--resume")
	if !strings.HasPrefix(path, filepath.Join(data, "subs", "1")+string(filepath.Separator)) || !strings.HasSuffix(path, "essai-analyste-1-1.jsonl") ||
		!slices.Contains(second.Args, "--allow-account-switch") {
		t.Fatalf("%q %q", path, second.Args)
	}
}

// Critère 16 : reprise refusée, puis session neuve sur le même abonnement.
func TestInstanceFallsBackToFreshSession(t *testing.T) {
	// Not parallel: switchBench changes the environment of the process.
	_, data := switchBench(t, map[string]string{"coupure": "300", "refus": ""}, nil)
	waitCall(t, data, 1)
	refused := waitCall(t, data, 2)
	fresh := waitCall(t, data, 3)
	if !slices.Contains(refused.Args, "--allow-account-switch") || slices.Contains(fresh.Args, "--resume") ||
		fresh.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "faux-2" {
		t.Fatalf("%+v\n%+v", refused, fresh)
	}
}

// Critère 16 : sans autre abonnement (poids 0), attente puis reprise seule sur le premier, par identifiant.
func TestInstanceWaitsWithoutOtherSubscription(t *testing.T) {
	// Not parallel: switchBench changes the environment of the process.
	_, data := switchBench(t, map[string]string{"coupure": "3"}, url.Values{"w-1": {"3"}, "w-2": {"0"}})
	waitCall(t, data, 1)
	second := waitCall(t, data, 2)
	if second.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "faux" || argAfter(second.Args, "--resume") != "essai-analyste-1-1" ||
		slices.Contains(second.Args, "--allow-account-switch") {
		t.Fatalf("%+v", second)
	}
}
