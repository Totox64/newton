package engine_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"newton/internal/runner"
	"newton/internal/store"
)

// setPrio tags a ticket in the database, as if it had been created with the tag.
func (b *bench) setPrio(t *testing.T, id int64) {
	t.Helper()
	if _, err := b.s.UpdateTicket(id, func(x *store.Ticket) { x.Prio = true }); err != nil {
		t.Fatal(err)
	}
}

func (b *bench) state(t *testing.T, id int64, state string) {
	t.Helper()
	if got := b.reload(t, id); got.State != state {
		t.Fatalf("ticket %d: state %s, want %s", id, got.State, state)
	}
}

// prioOverLimit returns a bench with a limit of one agent, where the agent of ticket 1 runs and ticket 3, tagged
// PRIO, has started over the limit. Each ticket has its own gate: finish(id) ends the agent of ticket id, then
// waits until a single agent is left.
func prioOverLimit(t *testing.T) (b *bench, finish func(id int64)) {
	t.Helper()
	// Filled before any agent starts, then only read.
	gates := map[int64]chan struct{}{}
	for id := range int64(3) {
		gates[id+1] = make(chan struct{})
	}
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		select {
		case <-gates[ticketOfSpec(sp)]:
		case <-ctx.Done():
		}
	})
	for _, title := range []string{"A", "B", "C"} {
		b.ticket(t, "feature", title)
	}
	// Registered after the cleanups of scripted, so run before them.
	t.Cleanup(func() {
		for _, gate := range gates {
			close(gate)
		}
		b.e.Wait()
	})
	b.maxAgents(t, 1)
	b.tick(t, 1)
	b.setPrio(t, 3)
	b.tick(t, 1)
	b.state(t, 3, "running")
	b.state(t, 2, "idle")

	// The PRIO agent counts: nothing else starts until the number is back under the limit.
	b.tick(t, 0)
	return b, func(id int64) {
		t.Helper()
		gates[id] <- struct{}{}
		waitFor(t, "end of an agent", func() bool { return b.e.SchedForTest().Agents == 1 })
	}
}

func TestPrioStartsOverAgentLimit(t *testing.T) {
	t.Parallel()
	b, finish := prioOverLimit(t)
	finish(1)
	b.state(t, 3, "running")
	b.tick(t, 0)
}

// The PRIO agent ends first: its ticket starts again at once, still over the limit.
func TestPrioRestartsOverAgentLimit(t *testing.T) {
	t.Parallel()
	b, finish := prioOverLimit(t)
	finish(3)
	b.state(t, 3, "idle")
	b.tick(t, 1)
	b.state(t, 3, "running")
	b.state(t, 2, "idle")
}

func TestPrioStartsBeforeAdvancedTicketsAndScout(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	release := b.f.hold()
	t.Cleanup(func() { release(); b.e.Wait() })
	b.maxAgents(t, 1)
	advanced := b.ticket(t, "feature", "advanced")
	b.s.UpdateTicket(advanced.ID, func(x *store.Ticket) { x.Step = "revue" })
	second := b.project(t, "second")
	urgent := b.ticketOf(t, second.ID, "urgent")
	b.setPrio(t, urgent.ID)
	b.sheetless() // the Éclaireur of the first project is waiting too
	b.tick(t, 1)
	b.state(t, urgent.ID, "running")
	b.state(t, advanced.ID, "idle")
}

func TestPrioStartsBeforeAudit(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	release := b.f.hold()
	t.Cleanup(func() { release(); b.e.Wait() })
	b.maxAgents(t, 1)
	if err := b.s.SetNewton(1, true); err != nil {
		t.Fatal(err)
	}
	if err := b.e.StartAudit(1); err != nil {
		t.Fatal(err)
	}
	urgent := b.ticket(t, "feature", "urgent")
	b.setPrio(t, urgent.ID)
	b.tick(t, 1)
	b.state(t, urgent.ID, "running")
	if a, ok, err := b.s.OpenAudit(); err != nil || !ok || a.State != store.AuditIdle {
		t.Fatalf("audit %+v %v", a, err)
	}
}

// Between PRIO tickets the usual order applies: the most advanced first.
func TestPrioTicketsFollowUsualOrder(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	release := b.f.hold()
	t.Cleanup(func() { release(); b.e.Wait() })
	b.maxAgents(t, 1)
	early := b.ticket(t, "feature", "early")
	second := b.project(t, "second")
	late := b.ticketOf(t, second.ID, "late")
	b.s.UpdateTicket(late.ID, func(x *store.Ticket) { x.Step = "revue" })
	b.setPrio(t, early.ID)
	b.setPrio(t, late.ID)
	b.tick(t, 2)
	first, _ := b.s.Project(1)
	other, _ := b.s.Project(second.ID)
	if other.LastServedAt >= first.LastServedAt {
		t.Fatalf("served at %d and %d", first.LastServedAt, other.LastServedAt)
	}
}

// The tag changes the order and the agent limit, nothing else.
func TestPrioDoesNotStartWaitingTickets(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	forbidden := b.project(t, "second")
	b.weights(t, forbidden.ID, map[int64]int{1: 0})
	ids := []int64{b.ticketOf(t, forbidden.ID, "no subscription").ID}
	for name, block := range map[string]func(*store.Ticket){
		"paused":     func(x *store.Ticket) { x.Paused = true },
		"error":      func(x *store.Ticket) { x.State = "error" },
		"question":   func(x *store.Ticket) { x.State = "question" },
		"validation": func(x *store.Ticket) { x.State = "validation" },
		"proposal":   func(x *store.Ticket) { x.Step = store.StepPropositions },
	} {
		tk := b.ticket(t, "feature", name)
		if _, err := b.s.UpdateTicket(tk.ID, block); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, tk.ID)
	}
	parent := b.ticket(t, "feature", "parent")
	b.s.UpdateTicket(parent.ID, func(x *store.Ticket) { x.Paused = true })
	ids = append(ids, b.childOf(t, parent, "child").ID)
	for _, id := range ids {
		b.setPrio(t, id)
	}
	b.tick(t, 0)
}

// The tag does not override the launches suspended for an update.
func TestPrioIsHeldWithOtherLaunches(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	release := b.f.hold()
	t.Cleanup(func() { release(); b.e.Wait() })
	urgent := b.ticket(t, "feature", "urgent")
	b.setPrio(t, urgent.ID)
	b.e.Hold(true)
	b.tick(t, 0)
	b.state(t, urgent.ID, "idle")
	b.e.Hold(false)
	b.tick(t, 1)
	b.state(t, urgent.ID, "running")
}

func (b *bench) queued() (ids []int64) {
	for _, c := range b.e.SchedForTest().Queue {
		ids = append(ids, c.TicketID)
	}
	return ids
}

func (b *bench) prio(t *testing.T, id int64, on bool) {
	t.Helper()
	if err := b.e.SetTicketPrio(id, on); err != nil {
		t.Fatal(err)
	}
}

// Setting and removing the tag applies to the commands already waiting, and to those sent afterwards by an agent
// that was already running.
func TestQueueFollowsPrio(t *testing.T) {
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
	b.tick(t, 4)
	want := func(ids ...int64) {
		t.Helper()
		waitFor(t, "queue", func() bool { return len(b.queued()) == len(ids) })
		if got := b.queued(); !slices.Equal(got, ids) {
			t.Errorf("queue %v, want %v", got, ids)
		}
	}
	want(2, 3)
	b.prio(t, 3, true)
	want(3, 2)
	if q := b.e.SchedForTest().Queue; !q[0].Prio || q[1].Prio {
		t.Errorf("%+v", q)
	}
	b.prio(t, 3, false)
	want(2, 3)
	b.prio(t, 4, true) // ticket 4 is running and has not sent its command yet
	close(send)
	want(4, 2, 3)
	close(finish)
	b.e.Wait()
}

// Removing the tag frees at once a command that the PRIO one was holding.
func TestRemovingPrioFreesHeldCommand(t *testing.T) {
	t.Parallel()
	var b *bench
	finish := make(chan struct{})
	passed := make(chan struct{})
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		id := ticketOfSpec(sp)
		if id > 1 {
			waitFor(t, "ticket 1 command", func() bool { return len(b.e.SchedForTest().Running) >= 1 })
		}
		if id == 3 {
			waitFor(t, "ticket 2 queued", func() bool { return len(b.e.SchedForTest().Queue) >= 1 })
		}
		c := h.run(map[int64]string{1: "sleep 30 #w5", 2: "true #w9", 3: "true #w2"}[id])
		if id == 3 {
			close(passed)
		}
		if id == 1 {
			<-finish
			if c != nil {
				c.Process.Kill()
			}
		}
		if c != nil {
			c.Wait()
		}
	})
	for _, title := range []string{"A", "B", "C"} {
		b.ticket(t, "feature", title)
	}
	b.setPrio(t, 2)
	b.tick(t, 3)
	waitFor(t, "both commands queued", func() bool { return slices.Equal(b.queued(), []int64{2, 3}) })
	b.prio(t, 2, false)
	select {
	case <-passed:
	case <-time.After(10 * time.Second):
		t.Error("the small command is still held")
	}
	close(finish)
	b.e.Wait()
}

func TestSetTicketPrioRefusals(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	done := b.ticket(t, "feature", "done")
	b.s.UpdateTicket(done.ID, func(x *store.Ticket) { x.Step = "termine" })
	err := b.e.SetTicketPrio(done.ID, true)
	if err == nil || err.Error() != "le ticket est terminé : son tag PRIO ne se change plus" || b.reload(t, done.ID).Prio {
		t.Fatal(err)
	}
	gone := b.ticket(t, "feature", "gone")
	b.s.UpdateTicket(gone.ID, func(x *store.Ticket) { x.Archived = true })
	for _, id := range []int64{gone.ID, 999} {
		if err := b.e.SetTicketPrio(id, true); !errors.Is(err, store.ErrNotFound) {
			t.Fatal(id, err)
		}
	}
	proposal := b.ticket(t, "feature", "proposal")
	b.s.UpdateTicket(proposal.ID, func(x *store.Ticket) { x.Step = store.StepPropositions })
	b.prio(t, proposal.ID, true)
	b.tick(t, 0)
	if !b.reload(t, proposal.ID).Prio {
		t.Fatal("tag not set on a proposal")
	}
}
