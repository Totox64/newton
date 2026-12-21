package main

import (
	"path/filepath"
	"testing"
	"time"

	"newton/internal/config"
	"newton/internal/store"
)

// Au démarrage, les données d'usage de plus de 90 jours sont supprimées, les autres restent.
func TestUsagePurgedAtBoot(t *testing.T) {
	data := t.TempDir()
	s, _ := store.Open(filepath.Join(data, "newton.db"))
	for _, age := range []time.Duration{91 * 24 * time.Hour, 10 * 24 * time.Hour} {
		if err := s.AddUsage(store.Usage{At: time.Now().Add(-age), Screen: store.ScreenProjets, Action: store.ActOuvrirEcran,
			Result: store.UsageAcceptee, Rank: store.UsageUnknown, Clicks: store.UsageUnknown}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	_, stop := start(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: "claude"})
	stop()
	s, _ = store.Open(filepath.Join(data, "newton.db"))
	defer s.Close()
	rows, _ := s.UsageRows()
	if len(rows) != 1 || time.Since(rows[0].At) > 11*24*time.Hour {
		t.Fatalf("%+v", rows)
	}
}
