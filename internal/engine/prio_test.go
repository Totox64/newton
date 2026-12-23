package engine_test

import (
	"testing"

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

func TestPrioStartsOverAgentLimit(t *testing.T) {
	b, gate := gatedOne(t, 3)
	b.maxAgents(t, 1)
	b.tick(t, 1)
	b.setPrio(t, 3)
	b.tick(t, 1)
	b.state(t, 3, "running")
	b.state(t, 2, "idle")

	// The PRIO agent counts: nothing else starts until the number is back under the limit.
	b.tick(t, 0)
	gate <- struct{}{}
	waitFor(t, "end of an agent", func() bool { return b.e.SchedForTest().Agents == 1 })
	b.tick(t, 0)
}

func TestPrioStartsBeforeAdvancedTicketsAndScout(t *testing.T) {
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
