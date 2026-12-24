package rejeu_test

import (
	"path/filepath"
	"testing"
	"time"

	"newton/internal/rejeu"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// A command weighed by the current rule only is not compared, but the current rule learns from it.
func TestReplayCommandAfterHeredoc(t *testing.T) {
	s, err := storetest.Open(filepath.Join(t.TempDir(), "newton.db"))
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

// The previous rule finds the measures of an action under its previous name, even if the current rule renames it.
func TestReplayOldActionRenamedByCurrentRule(t *testing.T) {
	s, err := storetest.Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	run, _ := s.StartProjectRun(p.ID, 1, "eclaireur", "haiku")
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	// "$T run" has no family: only the name of the action links the two measures.
	for i, cmd := range []string{"$T run", "cat > f <<EOF\nbonjour\nEOF\ngo test ./... && $T run"} {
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
	want := rejeu.Counts{Start: 1, Learned: 1, Under: 1, UnderHeavy: 1}
	renamed := rejeu.Counts{Start: 2, Under: 2, UnderHeavy: 2}
	if got.Commands != 2 || got.Old != want || got.New != renamed {
		t.Errorf("%+v", got)
	}
}
