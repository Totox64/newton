package main

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/config"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// Au démarrage, les données d'usage de plus de 90 jours sont supprimées, les autres restent.
func TestUsagePurgedAtBoot(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s, _ := storetest.Open(filepath.Join(data, "newton.db"))
	for _, age := range []time.Duration{91 * 24 * time.Hour, 10 * 24 * time.Hour} {
		if err := s.AddUsage(store.Usage{At: time.Now().Add(-age), Screen: store.ScreenProjets, Action: store.ActOuvrirEcran,
			Result: store.UsageAcceptee, Rank: store.UsageUnknown, Clicks: store.UsageUnknown}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	_, stop := start(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: "claude"})
	stop()
	s, _ = storetest.Open(filepath.Join(data, "newton.db"))
	defer s.Close()
	rows, _ := s.UsageRows()
	if len(rows) != 1 || time.Since(rows[0].At) > 11*24*time.Hour {
		t.Fatalf("%+v", rows)
	}
}

// sendBeacon envoie la balise d'ouverture d'écran, comme le ferait la page d'un navigateur.
func sendBeacon(t *testing.T, base string) {
	t.Helper()
	req, _ := http.NewRequest("POST", base+"/usage", strings.NewReader(url.Values{"a": {"ouvrir_ecran"}, "u": {"0123456789abcdef.1.1.reglages"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		t.Fatal(r.StatusCode)
	}
}

func usageRowsOf(t *testing.T, data string) []store.Usage {
	t.Helper()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.UsageRows()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// Une instance lancée avec --test enregistre dans la base de son propre dossier de données : celle de l'autre
// instance ne change pas.
func TestTestInstanceUsageStaysInItsOwnDatabase(t *testing.T) {
	// Not parallel: prepareTest changes the environment of the process.
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", "")
	real, test := t.TempDir(), t.TempDir()
	_, stopReal := start(t, config.Config{DataDir: real, Addr: "127.0.0.1:0", ClaudeBin: "claude"})
	baseTest, stopTest := start(t, config.Config{DataDir: test, Test: true, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t), GhBin: "gh-absent"})
	sendBeacon(t, baseTest)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(usageRowsOf(t, test)) == 0 {
		time.Sleep(50 * time.Millisecond)
	}
	stopTest()
	stopReal()
	if rows := usageRowsOf(t, test); len(rows) != 1 || rows[0].Screen != store.ScreenReglages || rows[0].Action != store.ActOuvrirEcran {
		t.Fatalf("base de l'instance de test : %+v", rows)
	}
	if rows := usageRowsOf(t, real); len(rows) != 0 {
		t.Fatalf("la base de l'autre instance a changé : %+v", rows)
	}
}
