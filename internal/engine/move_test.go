package engine_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"newton/internal/runner"
	"newton/internal/store"
)

func TestMovedFeatureStartsBeforeBug(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	release := b.f.hold()
	if err := b.s.SetMaxAgents(1); err != nil {
		t.Fatal(err)
	}
	bug := b.ticket(t, "bug", "A")
	feature := b.ticket(t, "feature", "B")
	if err := b.e.MoveBefore(feature.ID, bug.ID, "backlog"); err != nil {
		t.Fatal(err)
	}
	b.e.Tick(context.Background())
	got, _ := b.s.Ticket(feature.ID)
	other, _ := b.s.Ticket(bug.ID)
	release()
	b.e.Wait()
	if got.State != "running" || other.State != "idle" {
		t.Fatalf("feature %s, bug %s", got.State, other.State)
	}
}

func TestMoveBeforeRefusals(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	tk := b.ticket(t, "feature", "A")
	gone := b.ticket(t, "feature", "B")
	b.s.UpdateTicket(gone.ID, func(x *store.Ticket) { x.Archived = true })
	for _, id := range []int64{gone.ID, 999} {
		if err := b.e.MoveBefore(id, 0, "backlog"); !errors.Is(err, store.ErrNotFound) {
			t.Fatal(id, err)
		}
	}
	err := b.e.MoveBefore(tk.ID, 0, "revue")
	if err == nil || err.Error() != "déplacement impossible : le tableau a changé" {
		t.Fatal(err)
	}
}

// The order of the command queue follows a move, for commands already waiting and for those sent afterwards by an
// agent that was already running.
func TestQueueFollowsMoves(t *testing.T) {
	t.Parallel()
	var b *bench
	send := make(chan struct{})   // ticket 4 sends its command
	finish := make(chan struct{}) // ticket 1 ends, freeing the points
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch id := ticketOfSpec(sp); id {
		case 1:
			c := h.run("sleep 30 #w9")
			<-finish
			if c != nil {
				c.Process.Kill()
				c.Wait()
			}
		default:
			waitFor(t, "ticket 1 command", func() bool { return len(b.e.SchedForTest().Running) == 1 })
			// Tickets 2 and 3 arrive in this order.
			if id == 3 {
				waitFor(t, "ticket 2 queued", func() bool { return len(b.e.SchedForTest().Queue) >= 1 })
			}
			if id == 4 {
				<-send
			}
			if c := h.run("true #w5"); c != nil {
				c.Wait()
			}
		}
	})
	for _, title := range []string{"A", "B", "C", "D"} {
		b.ticket(t, "feature", title)
	}
	if n := b.e.Tick(context.Background()); n != 4 {
		t.Fatal("agents started:", n)
	}
	queue := func() (ids []int64) {
		for _, c := range b.e.SchedForTest().Queue {
			ids = append(ids, c.TicketID)
		}
		return ids
	}
	move := func(id, before int64) {
		t.Helper()
		tk, _ := b.s.Ticket(id)
		if err := b.e.MoveBefore(id, before, tk.Step); err != nil {
			t.Fatal(err)
		}
	}
	want := func(ids ...int64) {
		t.Helper()
		waitFor(t, "queue", func() bool { return len(queue()) == len(ids) })
		if got := queue(); !slices.Equal(got, ids) {
			t.Errorf("queue %v, want %v", got, ids)
		}
	}
	waitFor(t, "all tickets in the same column", func() bool {
		for id := int64(1); id <= 4; id++ {
			if tk, _ := b.s.Ticket(id); tk.Step != "specification" {
				return false
			}
		}
		return true
	})
	want(2, 3)
	move(3, 2)
	want(3, 2)
	move(4, 3) // ticket 4 is running and has not sent its command yet
	close(send)
	want(4, 3, 2)
	if err := b.e.MoveFirst(2); err != nil {
		t.Fatal(err)
	}
	want(2, 4, 3)
	close(finish)
	b.e.Wait()
}
