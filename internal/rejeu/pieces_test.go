package rejeu_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/rejeu"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// replay runs the replay on the commands of one project, one a minute, all of the same duration and peak of RAM.
func replay(t *testing.T, durationMS, peak int64, cmds ...string) rejeu.Result {
	t.Helper()
	s, err := storetest.Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	run, _ := s.StartProjectRun(p.ID, 1, "eclaireur", "haiku")
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	for i, cmd := range cmds {
		cpu := int64(1)
		if err := s.AddCommandMeasure(store.CommandMeasure{RunID: run.ID, Command: cmd, StartedAt: t0.Add(time.Duration(i) * time.Minute),
			DurationMS: durationMS, PeakBytes: &peak, CPUMS: &cpu}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := rejeu.Run(s, "/data", 8, 16<<30)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The current rule may estimate 0, the previous one never does.
func TestReplayEstimatedZero(t *testing.T) {
	got := replay(t, 100, 10<<20, "go vet ./a", "go vet ./b")
	if want := (rejeu.Counts{Start: 1, Estimated: 1, Over: 2, ShortHigh: 1}); got.Old != want {
		t.Errorf("previous %+v", got.Old)
	}
	if want := (rejeu.Counts{Start: 1, Estimated: 1, Right: 1, Over: 1, ShortHigh: 1}); got.New != want {
		t.Errorf("current %+v", got.New)
	}
	for _, line := range []string{"commandes justes : ancienne 0 (0 %), nouvelle 1 (50 %)\n", "surestimées"} {
		if !strings.Contains(got.Text(), line) {
			t.Errorf("missing %q:\n%s", line, got.Text())
		}
	}
}

// A command of no duration ends as it starts: it must not be weighed from its own measure.
func TestReplayCommandNeverSeesItself(t *testing.T) {
	got := replay(t, 0, 7<<30, "go test ./a")
	want := rejeu.Counts{Start: 1, Under: 1, UnderHeavy: 1, ShortHigh: 1}
	if got.Commands != 1 || got.Old != want || got.New != want {
		t.Errorf("%+v", got)
	}
}

// A command weighed by the current rule only is not compared, but the current rule learns from it.
func TestReplayCommandWeighedByCurrentRuleOnly(t *testing.T) {
	got := replay(t, 10000, 7<<30, "cd x\ngo test ./...", "go test ./...")
	if got.Commands != 1 || got.Old != (rejeu.Counts{Start: 1, Under: 1, UnderHeavy: 1}) || got.New != (rejeu.Counts{Learned: 1, Right: 1}) {
		t.Errorf("%+v", got)
	}
}
