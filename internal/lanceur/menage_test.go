package lanceur_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/update"
)

// Après un retour arrière aussi, les sauvegardes restent bornées : la plus récente gardée, les plus anciennes parties.
func TestRollBackKeepsBackupsBounded(t *testing.T) {
	r := newRig(t)
	old := time.Now().Add(-time.Hour)
	for i := range update.KeptBackups {
		path := filepath.Join(r.d.Backups(), fmt.Sprintf("ancienne-%d.db", i))
		at := old.Add(time.Duration(i) * time.Minute)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	r.version("neuf", "crash")
	r.start(20 * time.Second)
	r.update("neuf")
	r.wait("ancienne version relancée", func() bool { return strings.Count(r.log(), "vieux start") == 2 && responds(r.addr) })
	r.stop()
	saved, err := filepath.Glob(filepath.Join(r.d.Backups(), "*.db"))
	if err != nil || len(saved) != update.KeptBackups {
		t.Fatal(err, saved)
	}
	if _, err := os.Stat(filepath.Join(r.d.Backups(), "ancienne-0.db")); err == nil {
		t.Fatal("la plus ancienne est restée", saved)
	}
}
