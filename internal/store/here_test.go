package store

import (
	"errors"
	"reflect"
	"testing"
)

func treat(s *Store, ticketID, findingID int64) error {
	return s.TreatFindingHere(ticketID, findingID, func(*Ticket) error { return nil })
}

func waiting(t *testing.T, s *Store, ticketID int64) bool {
	t.Helper()
	tk, err := s.Ticket(ticketID)
	if err != nil {
		t.Fatal(err)
	}
	return tk.FindingsWaiting
}

func toSend(t *testing.T, s *Store, ticketID int64) (titles []string) {
	t.Helper()
	found, err := s.FindingsToSend(ticketID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		titles = append(titles, f.Title)
	}
	return titles
}

func TestTreatFindingHere(t *testing.T) {
	s, _, tk := findingStore(t)
	put(t, s, tk.ID, "revue", false, "a", "b")
	found, _ := s.Findings(tk.ID)
	if waiting(t, s, tk.ID) || found[0].Here || found[0].Sent {
		t.Fatalf("%+v", found)
	}
	var seen bool
	err := s.TreatFindingHere(tk.ID, found[0].ID, func(x *Ticket) error {
		seen = x.FindingsWaiting
		x.Step, x.FindingsWaiting = "developpement", false // the second one is computed, never written
		return nil
	})
	if err != nil || !seen {
		t.Fatal(err, seen)
	}
	got, _ := s.Ticket(tk.ID)
	if got.Step != "developpement" || !got.FindingsWaiting {
		t.Fatalf("%+v", got)
	}
	if after, _ := s.Findings(tk.ID); !after[0].Here || after[0].Sent || after[1].Here {
		t.Fatalf("%+v", after)
	}
	if after, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.FindingsWaiting = false }); err != nil || !after.FindingsWaiting {
		t.Fatalf("%+v %v", after, err)
	}
}

// Every refusal writes nothing, neither on the defect nor on the ticket.
func TestTreatFindingHereRefusals(t *testing.T) {
	s, p, tk := findingStore(t)
	other, _ := s.CreateTicket(p.ID, "bug", "autre", "d")
	existing, _ := s.CreateTicket(p.ID, "bug", "déjà là", "d")
	put(t, s, tk.ID, "revue", false, "écarté", "créé", "ici", "libre")
	found, _ := s.Findings(tk.ID)
	linked := report(t, s, tk.ID, existing.ID)
	if err := s.SetFindingDismissed(tk.ID, found[0].ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := fromFinding(s, p.ID, found[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := treat(s, tk.ID, found[2].ID); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Findings(tk.ID)
	for _, c := range []struct {
		name            string
		ticket, finding int64
		want            error
	}{
		{"écarté", tk.ID, found[0].ID, ErrFindingDismissed},
		{"ticket créé", tk.ID, found[1].ID, ErrFindingTaken},
		{"ticket existant", tk.ID, linked.ID, ErrFindingTaken},
		{"déjà traité ici", tk.ID, found[2].ID, ErrFindingHere},
		{"autre ticket", other.ID, found[3].ID, ErrNotFound},
		{"inconnu", tk.ID, 999, ErrNotFound},
	} {
		called := false
		err := s.TreatFindingHere(c.ticket, c.finding, func(*Ticket) error { called = true; return nil })
		if !errors.Is(err, c.want) || called {
			t.Errorf("%s : %v", c.name, err)
		}
	}
	if after, _ := s.Findings(tk.ID); !reflect.DeepEqual(after, before) {
		t.Fatalf("%+v", after)
	}
	refused := errors.New("refus")
	err := s.TreatFindingHere(tk.ID, found[3].ID, func(x *Ticket) error { x.Step = "developpement"; return refused })
	if got, _ := s.Ticket(tk.ID); !errors.Is(err, refused) || got.Step != "backlog" {
		t.Fatal(err, got.Step)
	}
	if after, _ := s.Findings(tk.ID); !reflect.DeepEqual(after, before) {
		t.Fatalf("défaut marqué malgré le refus : %+v", after)
	}
}

func TestDefectTreatedHereGivesNoTicketAndStays(t *testing.T) {
	s, p, tk := findingStore(t)
	put(t, s, tk.ID, "revue", false, "a")
	id := onlyFinding(t, s, tk.ID).ID
	if err := treat(s, tk.ID, id); err != nil {
		t.Fatal(err)
	}
	if _, err := fromFinding(s, p.ID, id); !errors.Is(err, ErrFindingHere) || countTickets(t, s) != 1 {
		t.Fatal(err)
	}
	if err := s.SetFindingDismissed(tk.ID, id, true); !errors.Is(err, ErrFindingHere) || onlyFinding(t, s, tk.ID).Dismissed {
		t.Fatal(err)
	}
}

// A defect is acquired only once a Developer run at or after the one which received it is done.
func TestFindingsToSend(t *testing.T) {
	s, p, tk := findingStore(t)
	sub, err := s.CreateSubscription("perso", "tok")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := s.CreateTicket(p.ID, "bug", "autre", "d")
	run := func(ticketID int64, agent, status string) int64 {
		t.Helper()
		r, err := s.StartRun(ticketID, sub.ID, agent, "sonnet")
		if err != nil {
			t.Fatal(err)
		}
		if status != "" {
			if err := s.FinishRun(r.ID, status, RunOutcome{}); err != nil {
				t.Fatal(err)
			}
		}
		return r.ID
	}
	run(tk.ID, "developpeur", "done") // before the click: it did not receive anything
	put(t, s, tk.ID, "revue", false, "a", "b", "non choisi")
	found, _ := s.Findings(tk.ID)
	for _, f := range found[:2] {
		if err := treat(s, tk.ID, f.ID); err != nil {
			t.Fatal(err)
		}
	}
	want := func(titles ...string) {
		t.Helper()
		if got := toSend(t, s, tk.ID); !reflect.DeepEqual(got, titles) {
			t.Fatalf("à envoyer : %q, attendu %q", got, titles)
		}
	}
	want("a", "b")

	failed := run(tk.ID, "developpeur", "failed")
	if err := s.MarkFindingsSent(failed, []int64{found[0].ID, found[1].ID, found[2].ID}); err != nil {
		t.Fatal(err)
	}
	if after, _ := s.Findings(tk.ID); !after[0].Sent || !after[1].Sent || after[2].Sent {
		t.Fatalf("%+v", after)
	}
	if waiting(t, s, tk.ID) {
		t.Fatal("défaut envoyé encore en attente")
	}
	want("a", "b")
	run(tk.ID, "relecteur", "done")
	run(other.ID, "developpeur", "done")
	want("a", "b")
	run(tk.ID, "developpeur", "done")
	want()
	if err := s.MarkFindingsSent(failed, nil); err != nil {
		t.Fatal(err)
	}
}
