package engine_test

// On GitHub, Newton asks for the automatic merge and never merges itself.

import (
	"errors"
	"testing"
	"time"

	"newton/internal/forge"
	"newton/internal/store"
)

const autoMergeRefused = "Auto merge is not allowed for this repository."

func (b *bench) reloadPR(t *testing.T, id int64) store.Ticket {
	t.Helper()
	tk, err := b.s.Ticket(id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestGitHubMergeIsLeftToGitHub(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	tk := b.toCI(t, "Filtre")
	if b.ff.count("AutoMerge 1 squash feat: filtre") != 1 {
		t.Fatalf("%v", b.ff.calls)
	}
	b.poll()
	if got := b.reloadPR(t, tk.ID); got.State != "ci" || got.PRReady != "verte" || got.AutoMergeRefusal != "" {
		t.Fatalf("%+v", got)
	}
	// Waiting for the merge has no limit, and writes nothing.
	before, _ := b.s.Changes()
	b.advance(3 * time.Hour)
	b.drain()
	b.poll()
	if got := b.reloadPR(t, tk.ID); got.State != "ci" || got.Error != "" {
		t.Fatalf("%+v", got)
	}
	if after, _ := b.s.Changes(); after != before {
		t.Fatalf("the database changes while waiting (%d → %d)", before, after)
	}
	b.ff.set(forge.Status{State: "MERGED"})
	b.poll()
	if got := b.reloadPR(t, tk.ID); got.Step != "termine" || got.Branch != "" || remoteHas(t, b, tk.Branch) {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

func TestLocalRemoteStillMerges(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.ff.set(open("pass"))
	tk := b.toCI(t, "Filtre")
	b.poll()
	if got := b.reloadPR(t, tk.ID); got.Step != "termine" || b.ff.count("Merge 1 squash h1") != 1 || b.ff.count("AutoMerge") != 0 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

func TestRefusedAutoMergeWaitsAndIsNotedOnce(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.refusal = autoMergeRefused
	b.ff.set(open("pending"))
	tk := b.toCI(t, "Filtre")
	if got := b.reloadPR(t, tk.ID); got.AutoMergeRefusal != autoMergeRefused || got.Error != "" || got.Retries != 0 {
		t.Fatalf("%+v", got)
	}
	// A fix pushed on the same PR asks again; the same refusal is not noted twice.
	b.ff.set(open("fail"), open("pending"))
	b.poll()
	if got := b.reloadPR(t, tk.ID); got.State != "ci" || got.AutoMergeRefusal != autoMergeRefused || b.ff.count("AutoMerge 1") != 2 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
	events := eventsOf(t, b.s, store.EventFusionAutoRefusee)
	want := "PR #1 : Auto merge is not allowed for this repository. La PR est à fusionner à la main."
	if len(events) != 1 || events[0].TicketID != tk.ID || events[0].Message != want {
		t.Fatalf("%+v", events)
	}
}

func TestAutoMergeErrorRetriesThenStops(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "code.txt", "x\n") })
	b.ff.autoMergeErr = errors.New("gh api graphql : réseau coupé")
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	got := b.reloadPR(t, tk.ID)
	if got.State != "failed" || got.Error != "gh api graphql : réseau coupé" || got.PRNumber != 1 || b.ff.count("AutoMerge") != 2 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

// Checks that start again after a long wait open a new delay instead of stopping the ticket at once.
func TestChecksStartingAgainAfterALongWait(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	tk := b.toCI(t, "Filtre")
	b.poll()
	b.ff.set(open("pending"))
	b.advance(3 * time.Hour)
	b.drain()
	if got := b.reloadPR(t, tk.ID); got.State != "ci" || got.PRReady != "" || got.CISince != b.clock().Unix() {
		t.Fatalf("%+v", got)
	}
}

func TestGitHubProjectWithoutCI(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open())
	tk := b.toCI(t, "Filtre")
	b.poll()
	if got := b.reloadPR(t, tk.ID); got.PRReady != "" {
		t.Fatalf("ready before the delay: %+v", got)
	}
	b.advance(3 * time.Minute)
	b.drain()
	if got := b.reloadPR(t, tk.ID); got.State != "ci" || got.PRReady != "sans ci" {
		t.Fatalf("%+v", got)
	}
	if p, _ := b.s.Project(1); !p.NoCI {
		t.Fatal("project not marked without CI")
	}
	b.ff.set(open("pass"))
	b.poll()
	if p, _ := b.s.Project(1); p.NoCI {
		t.Fatal("mark kept although a check is seen")
	}
	if got := b.reloadPR(t, tk.ID); got.PRReady != "verte" {
		t.Fatalf("%+v", got)
	}
}
