package rejeu_test

import (
	"path/filepath"
	"testing"
	"time"

	"newton/internal/rejeu"
	"newton/internal/store"
)

// A command weighed by the current rule only is not compared, but the current rule learns from it.
func TestReplayCommandAfterHeredoc(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	run, _ := s.StartProjectRun(p.ID, 1, "eclaireur", "haiku")
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	for i, cmd := range []string{"cat > f <<EOF\nbonjour\nEOF\ngo test ./...", "go test ./..."} {
		peak, cpu := int64(7<<30), int64(1)
		if err := s.AddCommandMeasure(store.CommandMeasure{RunID: run.ID, Command: cmd, StartedAt: t0.Add(time.Duration(i) * time.Minute),
			DurationMS: 10000, PeakBytes: &peak, CPUMS: &cpu}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := rejeu.Run(s, "/data", 8, 16<<30)
	if err != nil {
		t.Fatal(err)
	}
	if got.Commands != 1 || got.Old != (rejeu.Counts{Start: 1, Under: 1, UnderHeavy: 1}) || got.New != (rejeu.Counts{Learned: 1}) {
		t.Errorf("%+v", got)
	}
}
