package rejeu_test

import (
	"path/filepath"
	"testing"
	"time"

	"newton/internal/rejeu"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// A command placed after a heredoc is weighed by both rules.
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
	want := rejeu.Counts{Start: 1, Learned: 1, Right: 1, Under: 1, UnderHeavy: 1}
	if got.Commands != 2 || got.Old != want || got.New != want {
		t.Errorf("%+v", got)
	}
}

// The previous rule estimates from groups of commands, the current one from the pieces: only it knows "$T run".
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
	// "$T run" has no family, but it is a program like any other for the current rule.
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
	previous := rejeu.Counts{Start: 2, Under: 2, UnderHeavy: 2}
	current := rejeu.Counts{Start: 1, Estimated: 1, Right: 1, Under: 1, UnderHeavy: 1}
	if got.Commands != 2 || got.Old != previous || got.New != current {
		t.Errorf("%+v", got)
	}
}
