package rejeu_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"newton/internal/rejeu"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// replayAllocs records n commands and returns the number of allocations of their replay, insertions excluded.
func replayAllocs(t *testing.T, n int) float64 {
	t.Helper()
	s, err := storetest.Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, err := s.CreateProject("p", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSubscription("a", "tok"); err != nil {
		t.Fatal(err)
	}
	run, err := s.StartProjectRun(p.ID, 1, "eclaireur", "haiku")
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	for i := range n {
		peak, cpu := int64(1<<30), int64(4000)
		// All different but alike, so that going back over the close commands only is seen too.
		cmd := fmt.Sprintf("cd pkg%d && go test ./pkg%d -run Test%d && python3 scripts/s%d.py", i, i, i, i)
		if err := s.AddCommandMeasure(store.CommandMeasure{RunID: run.ID, Command: cmd,
			StartedAt: t0.Add(time.Duration(i) * 20 * time.Second), DurationMS: 5000, PeakBytes: &peak, CPUMS: &cpu}); err != nil {
			t.Fatal(err)
		}
	}
	var got rejeu.Result
	allocs := testing.AllocsPerRun(1, func() { got, err = rejeu.Run(s, "/data", 8, 16<<30) })
	if err != nil {
		t.Fatal(err)
	}
	// A replay which weighs nothing would pass without doing any work.
	if got.Commands != n {
		t.Fatalf("%d commandes rejouées, %d attendues", got.Commands, n)
	}
	return allocs
}

// The work of a replay must grow about as the history, not as its square. Allocations are counted rather than
// time, which depends on the load of the machine: going back over the measures allocates for each of them.
// Not parallel: testing.AllocsPerRun counts the allocations of the whole process and panics in a parallel test.
func TestReplayWorkGrowsWithHistory(t *testing.T) {
	const (
		small, large = 100, 400
		// Four times the history: about 4 times the work if linear, up to 16 times if quadratic.
		limit = 8.0
	)
	a, b := replayAllocs(t, small), replayAllocs(t, large)
	ratio := b / a
	t.Logf("%.0f allocations pour %d commandes, %.0f pour %d, soit ×%.1f", a, small, b, large, ratio)
	if ratio > limit {
		t.Errorf("le travail du rejeu croît trop vite avec l'historique : %.0f allocations pour %d commandes, %.0f pour %d, soit ×%.1f (attendu ×%.0f au plus)",
			a, small, b, large, ratio, limit)
	}
}
