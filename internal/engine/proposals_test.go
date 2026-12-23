package engine_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

func (b *bench) proposal(t *testing.T, title string) store.Ticket {
	t.Helper()
	tk, err := b.s.CreateProposal(1, "feature", title, "description de "+title, store.Origin{Audit: "1", Pass: "Code"})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func (b *bench) get(t *testing.T, id int64) store.Ticket {
	t.Helper()
	tk, err := b.s.Ticket(id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestProposalNeverStarts(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	p := b.proposal(t, "idée")
	if err := b.s.SetProjectAutonomous(1, true); err != nil {
		t.Fatal(err)
	}
	if err := b.e.SetTicketAutonomous(p.ID, "oui"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		b.drain()
	}
	got := b.get(t, p.ID)
	if got.Step != store.StepPropositions || got.State != "idle" || got.Agent != "" || got.Branch != "" || got.PortBase != 0 {
		t.Fatalf("%+v", got)
	}
	if len(b.f.all()) != 0 {
		t.Fatal("un agent a été lancé")
	}
}

func TestProposalsTakeNoSlot(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	for _, title := range []string{"p1", "p2", "p3", "p4"} {
		b.proposal(t, title)
	}
	for _, title := range []string{"a", "b", "c"} {
		b.ticket(t, "feature", title)
	}
	release := b.f.hold()
	defer func() { release(); b.e.Wait() }()
	if n := b.e.Tick(context.Background()); n != 3 {
		t.Fatal("lancements :", n)
	}
}

func TestValidateProposalOnce(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	p := b.proposal(t, "idée")
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = b.e.ValidateProposal(p.ID)
		}()
	}
	wg.Wait()
	ok, refused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, workflow.ErrNotWaiting):
			refused++
		}
	}
	if ok != 1 || refused != 1 {
		t.Fatal(errs)
	}
	if got := b.get(t, p.ID); got.Step != "backlog" {
		t.Fatalf("%+v", got)
	}
	release := b.f.hold()
	if n := b.e.Tick(context.Background()); n != 1 {
		t.Fatal("lancements :", n)
	}
	for range 500 {
		if len(b.f.callsOf("analyste")) > 0 {
			break
		}
		sleepShort()
	}
	// Validée, c'est un ticket ordinaire : la pause et l'annulation remarchent.
	if err := b.e.SetPaused(p.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := b.e.Cancel(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	release()
	b.e.Wait()
	if n := len(b.f.callsOf("analyste")); n != 1 {
		t.Fatal("exécutions de l'Analyste :", n)
	}
}

func TestProposalRefusesPauseAndCancel(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	first := b.proposal(t, "une")
	p := b.proposal(t, "deux")
	before := b.get(t, p.ID)
	for name, err := range map[string]error{
		"pause":      b.e.SetPaused(p.ID, true),
		"reprise":    b.e.SetPaused(p.ID, false),
		"annulation": b.e.Cancel(context.Background(), p.ID),
	} {
		if !errors.Is(err, workflow.ErrProposal) {
			t.Error(name, err)
		}
	}
	if after := b.get(t, p.ID); after != before {
		t.Fatalf("%+v -> %+v", before, after)
	}
	if err := b.e.MoveFirst(p.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	all, _ := b.s.TicketsByProject(1)
	if len(all) != 2 || all[0].ID != p.ID || all[1].ID != first.ID || all[0].Step != store.StepPropositions || len(b.f.all()) != 0 {
		t.Fatalf("%+v", all)
	}
}

func TestRejectProposal(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	p := b.proposal(t, "idée")
	tk := b.ticket(t, "bug", "ordinaire")
	if err := b.e.RejectProposal(p.ID, " \n "); err == nil {
		t.Fatal("motif vide accepté")
	}
	if got := b.get(t, p.ID); got.Archived {
		t.Fatal("archivée sans motif")
	}
	if err := b.e.RejectProposal(tk.ID, "non"); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal(err)
	}
	if err := b.e.RejectProposal(p.ID, "  déjà fait  "); err != nil {
		t.Fatal(err)
	}
	if err := b.e.RejectProposal(p.ID, "encore"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if err := b.e.ValidateProposal(p.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if err := b.e.ValidateProposal(999); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	list, err := b.s.Rejections(1)
	if err != nil || len(list) != 1 || list[0].Reason != "déjà fait" {
		t.Fatalf("%+v %v", list, err)
	}
	b.happy()
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true })
	b.drain()
	if n := b.ff.count(""); n != 0 {
		t.Fatal("appels à la plateforme :", n)
	}
}
