package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/config"
)

// waitPage attend que la page contienne want.
func waitPage(t *testing.T, u, want string) string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		b := get(t, u)
		if strings.Contains(b, want) {
			return b
		}
		if time.Now().After(deadline) {
			t.Fatalf("%q jamais affiché :\n%s", want, b)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestTestInstanceReplaysAudit(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", "")
	t.Setenv("FAKECLAUDE_RECORD_DIR", "")
	source := cloneOf(t, remote(t))
	cfg := config.Config{Test: true, DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: buildFake(t), GhBin: "gh-absent", SourceDir: source}
	base, stop := start(t, cfg)
	post(t, base, "/projets", url.Values{"name": {"source"}, "remote_url": {source}})
	project := base + "/projets/1"
	// Aucun audit automatique sur l'instance de test.
	waitPage(t, project, "écrite")
	if page := get(t, project); !strings.Contains(page, "Aucun audit pour l'instant") {
		t.Fatal(page)
	}

	post(t, base, "/projets/1/audit", nil)
	waitPage(t, project, "<b>2 propositions créées</b>, 0 écartée.")
	// Relue après la fin de l'audit : le premier rendu a pu lire les tickets avant la dernière passe.
	page := get(t, project)
	if strings.Count(page, "<td>Auditeur</td>") != 3 || strings.Count(page, "card proposition") != 3 { // avec la proposition d'exemple
		t.Fatal(page)
	}
	if card := get(t, base+"/tickets/2"); !strings.Contains(card, "Origine : <b>audit 1</b> · passe <b>fiabilité</b>") {
		t.Fatal(card)
	}

	witness := func(name string) string { return filepath.Join(cfg.DataDir, "scenario", name) }
	if err := os.WriteFile(witness("audit-vide"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	post(t, base, "/projets/1/audit", nil)
	waitPage(t, project, "<b>Rien à proposer.</b>")
	os.Remove(witness("audit-vide"))

	os.WriteFile(witness("audit-echec"), []byte("usage"), 0o600)
	post(t, base, "/projets/1/audit", nil)
	waitPage(t, project, "Passe <b>usage</b> en échec deux fois")
	waitPage(t, base+"/a-traiter?audit=3", "Audit arrêté · source")
	os.Remove(witness("audit-echec"))
	post(t, base, "/projets/1/audit/relancer", nil)
	waitPage(t, project, "Audit 3 · terminé")
	stop()
}
