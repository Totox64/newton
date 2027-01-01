package engine_test

import (
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

// uiBench is a bench whose Analyst says that the ticket touches the interface.
func uiBench(t *testing.T) (*bench, store.Ticket) {
	t.Helper()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", out(`,"touches_ui":true`))
	return b, b.ticket(t, "feature", "Filtre")
}

func (b *bench) atMockup(t *testing.T, id int64) {
	t.Helper()
	if got, _ := b.s.Ticket(id); !workflow.AtMockupStop(got) {
		t.Fatalf("pas à l'arrêt maquette : %+v", got)
	}
}

func (b *bench) atArchitecture(t *testing.T, id int64) {
	t.Helper()
	if got, _ := b.s.Ticket(id); got.Step != "specification" || got.State != "validation" || got.Agent != "" {
		t.Fatalf("pas à l'arrêt architecture : %+v", got)
	}
}

func (b *bench) validate(t *testing.T, id int64) {
	t.Helper()
	if err := b.e.Validate(id); err != nil {
		t.Fatal(err)
	}
	b.drain()
}

func (b *bench) change(t *testing.T, id int64, part string) {
	t.Helper()
	if err := b.e.RequestChange(id, part, "plus court"); err != nil {
		t.Fatal(err)
	}
	b.drain()
}

func TestArchitectWaitsForTheMockup(t *testing.T) {
	t.Parallel()
	b, tk := uiBench(t)
	b.drain()
	b.atMockup(t, tk.ID)
	expect(t, b.launches(t, tk.ID, 0), "analyste premiere normal", "designer premiere normal")
	b.validate(t, tk.ID)
	b.atArchitecture(t, tk.ID)
	expect(t, b.launches(t, tk.ID, 2), "architecte premiere normal")
	b.validate(t, tk.ID)
	expect(t, b.launches(t, tk.ID, 3)[:1], "developpeur premiere normal")
}

// The architecture a mockup stop avoids redoing is written for the first time: its run counts as a first one.
func TestDesignRedoneAtTheMockupStop(t *testing.T) {
	t.Parallel()
	b, tk := uiBench(t)
	b.drain()
	b.change(t, tk.ID, "design")
	b.atMockup(t, tk.ID)
	expect(t, b.launches(t, tk.ID, 2), "designer modification normal")
	b.validate(t, tk.ID)
	b.atArchitecture(t, tk.ID)
	expect(t, b.launches(t, tk.ID, 3), "architecte premiere normal")
}

func TestSpecRedoneWithoutInterfaceAtTheMockupStop(t *testing.T) {
	t.Parallel()
	b, tk := uiBench(t)
	b.f.set("analyste", out(`,"touches_ui":true`), out(""))
	b.drain()
	b.change(t, tk.ID, "spec")
	b.atArchitecture(t, tk.ID)
	if m, _ := b.s.Sections(tk.ID); m["design"] != "" || m["architecture"] == "" {
		t.Fatalf("%v", m)
	}
	expect(t, b.launches(t, tk.ID, 2), "analyste modification normal", "architecte premiere normal")
}

func TestChangesAtTheArchitectureStop(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		part string
		want []string // runs before the mockup stop, if the ticket goes back to it
	}{
		{"spec", []string{"analyste modification normal", "designer modification normal"}},
		{"design", []string{"designer modification normal"}},
		{"architecture", nil},
	} {
		t.Run(c.part, func(t *testing.T) {
			t.Parallel()
			b, tk := uiBench(t)
			b.drain()
			b.validate(t, tk.ID)
			b.change(t, tk.ID, c.part)
			if c.want != nil {
				b.atMockup(t, tk.ID)
				expect(t, b.launches(t, tk.ID, 3), c.want...)
				b.validate(t, tk.ID)
			}
			b.atArchitecture(t, tk.ID)
			expect(t, b.launches(t, tk.ID, 3+len(c.want)), "architecte modification normal")
		})
	}
}

func TestAutonomousReleasesTheMockupStop(t *testing.T) {
	t.Parallel()
	b, tk := uiBench(t)
	b.drain()
	b.atMockup(t, tk.ID)
	b.s.SetProjectAutonomous(1, true)
	b.drain()
	expect(t, b.launches(t, tk.ID, 2)[:2], "architecte premiere normal", "developpeur premiere normal")
}

func TestNoLongerAutonomousDuringTheDesigner(t *testing.T) {
	t.Parallel()
	b, tk := uiBench(t)
	b.s.SetProjectAutonomous(1, true)
	b.f.do("designer", func(string) { b.s.SetProjectAutonomous(1, false) })
	b.drain()
	b.atMockup(t, tk.ID)
}

// A ticket already waiting at the architecture stop when Newton is updated stays on its way.
func TestArchitectureStopReachedBeforeTheUpdate(t *testing.T) {
	t.Parallel()
	b, tk := uiBench(t)
	b.drain()
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Agent = "" })
	b.validate(t, tk.ID)
	expect(t, b.launches(t, tk.ID, 2)[:1], "developpeur premiere normal")
}
