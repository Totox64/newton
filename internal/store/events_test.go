package store_test

import (
	"testing"
	"time"

	"newton/internal/store"
)

func TestEventRetentionIs90Days(t *testing.T) {
	if store.EventRetention != 90*24*time.Hour {
		t.Fatal(store.EventRetention)
	}
}

func TestAddEventDeducesProjectAndRejectsUnknownKind(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	r, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	sr, _ := s.StartProjectRun(p.ID, 1, "eclaireur", "haiku")

	if err := s.AddEvent(store.Event{Kind: "inconnu", Message: "x"}); err == nil {
		t.Fatal("type hors liste accepté")
	}
	if err := s.AddEvent(store.Event{Kind: store.EventEchec, Message: "m", RunID: r.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddEvent(store.Event{Kind: store.EventEchec, Message: "m", RunID: sr.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddEvent(store.Event{Kind: store.EventErreurServeur, Message: "m"}); err != nil {
		t.Fatal(err)
	}
	evs, _ := s.Events()
	if len(evs) != 3 {
		t.Fatalf("%+v", evs)
	}
	for _, e := range evs[:2] {
		if e.ProjectID != p.ID || e.SubscriptionID != 1 || e.At.IsZero() {
			t.Fatalf("%+v", e)
		}
	}
	if evs[0].TicketID != tk.ID || evs[1].TicketID != 0 {
		t.Fatalf("ticket : %+v", evs)
	}
	if evs[2].ProjectID != 0 || evs[2].RunID != 0 {
		t.Fatalf("%+v", evs[2])
	}
}

func TestPurgeEventsOnlyTouchesEvents(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	r, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	s.AddReturn(tk.ID, "ci", 0)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	s.AddEvent(store.Event{At: now.Add(-91 * 24 * time.Hour), Kind: store.EventEchec, Message: "vieux"})
	s.AddEvent(store.Event{At: now.Add(-89 * 24 * time.Hour), Kind: store.EventEchec, Message: "récent"})
	n, err := s.PurgeEvents(now.Add(-store.EventRetention))
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	evs, _ := s.Events()
	if len(evs) != 1 || evs[0].Message != "récent" {
		t.Fatalf("%+v", evs)
	}
	if rs, _ := s.RunsByTicket(tk.ID); len(rs) != 1 || rs[0].ID != r.ID {
		t.Fatal(rs)
	}
	if rt, _ := s.Returns(tk.ID); len(rt) != 1 {
		t.Fatal(rt)
	}
}
