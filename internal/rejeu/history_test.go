package rejeu_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"newton/internal/rejeu"
	"newton/internal/store"
)

// TestReplayHistory replays the commands an instance has really recorded and checks how right the weights are. It
// needs the data directory of that instance in NEWTON_REPLAY_DATA. The database is only read: the replay works on a
// copy without secrets. The output gives figures only, no command text.
func TestReplayHistory(t *testing.T) {
	data := os.Getenv("NEWTON_REPLAY_DATA")
	if data == "" {
		t.Skip("NEWTON_REPLAY_DATA absent : indiquer le dossier de données d'une instance pour rejouer son historique")
	}
	// The recorded history, the machine share and the machine the targets were set on.
	const (
		until           = "2026-12-26T18:45:00Z"
		cpuShare        = 85
		memShare        = 50
		cores           = 8
		memory   uint64 = 16271380 << 10
	)

	source, err := store.OpenReadOnly(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	path := filepath.Join(t.TempDir(), "newton.db")
	if err := source.CopyTo(path); err != nil {
		t.Fatal(err)
	}
	copied, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`DELETE FROM command_weight_origins WHERE measure_id IN (SELECT id FROM command_measures WHERE julianday(started_at) > julianday(?))`,
		`DELETE FROM command_measures WHERE julianday(started_at) > julianday(?)`,
	} {
		if _, err := db.Exec(q, until); err != nil {
			t.Fatal(err)
		}
	}
	if err := copied.SetMachineShare(cpuShare, memShare); err != nil {
		t.Fatal(err)
	}

	// The real data directory, not the one of the copy: the working directories of the commands are read from it.
	r, err := rejeu.Run(copied, data, cores, memory)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + r.Text())
	if r.Commands == 0 {
		t.Fatal("aucune commande rejouée")
	}
	share := func(n int) float64 { return 100 * float64(n) / float64(r.Commands) }
	right, under, heavy := share(r.New.Right), share(r.New.Under), share(r.New.UnderHeavy)
	t.Logf("nouvelle règle : justes %.2f %%, sous-estimées %.2f %%, lourdes sous-estimées %.2f %%, surestimées %.2f %%",
		right, under, heavy, share(r.New.Over))
	if right < 58 {
		t.Errorf("justes %.2f %%, attendu au moins 58 %%", right)
	}
	if under > 14 {
		t.Errorf("sous-estimées %.2f %%, attendu au plus 14 %%", under)
	}
	if heavy > 5.3 {
		t.Errorf("lourdes sous-estimées %.2f %%, attendu au plus 5,3 %%", heavy)
	}
}
