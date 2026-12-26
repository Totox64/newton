package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"newton/internal/forge"
	"newton/internal/store"
)

func (b *bench) childOf(t *testing.T, parent store.Ticket, title string) store.Ticket {
	t.Helper()
	tk, err := b.s.CreateChildTicket(1, parent.ID, "feature", title, "description")
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (b *bench) reload(t *testing.T, id int64) store.Ticket {
	t.Helper()
	tk, err := b.s.Ticket(id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// notStarted checks that nothing was done for the ticket: no branch, no worktree.
func (b *bench) notStarted(t *testing.T, id int64) {
	t.Helper()
	got := b.reload(t, id)
	if got.Step != "backlog" || got.Branch != "" || exists(filepath.Join(b.data, "worktrees", "boutique", itoa(id))) {
		t.Fatalf("ticket %d started: %+v", id, got)
	}
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

func TestChildWaitsWhileParentIsNotDone(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	parent := b.ticket(t, "feature", "parent")
	if err := b.e.SetPaused(parent.ID, true); err != nil {
		t.Fatal(err)
	}
	child := b.childOf(t, parent, "enfant")
	b.drain()
	if err := b.e.MoveFirst(child.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if n := len(b.f.all()); n != 0 {
		t.Fatalf("%d agent runs", n)
	}
	b.notStarted(t, child.ID)

	// The other tickets of the project start as usual.
	other := b.ticket(t, "feature", "autre")
	b.drain()
	if got := b.reload(t, other.ID); got.Step == "backlog" {
		t.Fatalf("%+v", got)
	}
	b.notStarted(t, child.ID)
}

// childStartsAfterMerge merges the parent, by Newton or by hand, then checks that the child starts from its work.
func childStartsAfterMerge(t *testing.T, byHand bool) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.local = !byHand
	if byHand {
		b.ff.set(forge.Status{State: "MERGED"})
	} else {
		b.ff.set(open("pass"))
	}
	parent := b.toCI(t, "Filtre")
	child := b.childOf(t, parent, "enfant")
	b.drain()
	b.notStarted(t, child.ID)

	// The fake platform does not move main: do it in its place.
	git(t, filepath.Join(b.data, "repos", "boutique"), "push", "origin", parent.Branch+":main")
	var seen []string
	b.f.do("developpeur", func(dir string) {
		content, _ := os.ReadFile(filepath.Join(dir, "code.txt"))
		seen = append(seen, string(content))
		commitFile(t, dir, "child.txt", "x\n")
	})
	b.poll()

	if got := b.reload(t, parent.ID); got.Step != "termine" {
		t.Fatalf("parent: %+v", got)
	}
	if got := b.reload(t, child.ID); got.Step == "backlog" {
		t.Fatalf("the child did not start: %+v", got)
	}
	if len(seen) == 0 || seen[0] != "Filtre 1\n" {
		t.Fatalf("the child's worktree lacks the parent's work: %q", seen)
	}
}

func TestChildStartsWhenParentIsMergedByNewton(t *testing.T) { childStartsAfterMerge(t, false) }

func TestChildStartsWhenParentIsMergedByHand(t *testing.T) { childStartsAfterMerge(t, true) }

func TestChildStartsWhenParentIsCancelled(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	parent := b.ticket(t, "feature", "parent")
	b.e.SetPaused(parent.ID, true)
	child := b.childOf(t, parent, "enfant")
	b.drain()
	b.notStarted(t, child.ID)
	if err := b.e.Cancel(context.Background(), parent.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if got := b.reload(t, child.ID); got.Step == "backlog" {
		t.Fatalf("%+v", got)
	}
}

func TestPausedChildStartsOnlyWhenResumed(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	parent := b.ticket(t, "feature", "parent")
	b.e.SetPaused(parent.ID, true)
	child := b.childOf(t, parent, "enfant")
	b.e.SetPaused(child.ID, true)
	if err := b.e.Cancel(context.Background(), parent.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	b.notStarted(t, child.ID)
	if err := b.e.SetPaused(child.ID, false); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if got := b.reload(t, child.ID); got.Step == "backlog" {
		t.Fatalf("%+v", got)
	}
}
