package web_test

import (
	"fmt"
	"net/url"
	"testing"

	"newton/internal/store"
)

// matched records on the ticket a defect for which the agent named an existing ticket, and returns it.
func matched(t *testing.T, s *store.Store, ticketID, existing int64, title string) store.Finding {
	t.Helper()
	if err := s.PutPart(ticketID, "revue", "Texte", false,
		[]store.Finding{{Title: title, Description: "Constaté dans **" + title + "**.", Existing: existing}}); err != nil {
		t.Fatal(err)
	}
	found, err := s.Findings(ticketID)
	if err != nil {
		t.Fatal(err)
	}
	return found[len(found)-1]
}

func unlinkPath(f store.Finding) string {
	return fmt.Sprintf("/tickets/%d/defauts/%d/rapprochement", f.TicketID, f.ID)
}

func TestSheetShowsTheExistingTicket(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	other, err := s.CreateTicket(tk.ProjectID, "bug", "Menu coupé", "d")
	if err != nil {
		t.Fatal(err)
	}
	f := matched(t, s, tk.ID, other.ID, "Le menu sort")

	b := foundBlock(t, h, "/tickets/1?partie=spec&de=kanban")
	expect(t, b, `<section class="found all-done">`, "<span>1 signalé · il a un ticket</span>")
	e := item(t, b, f.ID)
	expect(t, e, "<h3>Le menu sort</h3>", "<strong>Le menu sort</strong>", "Revue</a>",
		fmt.Sprintf(`Ticket existant : <a href="/tickets/%d">#%d · Menu coupé</a>`, other.ID, other.ID),
		`Backlog · <span class="s ">en attente</span>`,
		fmt.Sprintf(`<form method="post" action="%s">`, unlinkPath(f)), `name="partie" value="spec"`,
		`name="de" value="kanban"`, `<button class="quiet">Pas le même sujet</button>`)
	expectNone(t, e, "Créer un ticket", "Écarter", "Traiter ici", "Ticket créé")

	// Done since: the defect stays attached to it.
	s.UpdateTicket(other.ID, func(x *store.Ticket) { x.Step = "termine" })
	b = foundBlock(t, h, "/tickets/1")
	expect(t, b, "<span>1 signalé · il a un ticket</span>")
	e = item(t, b, f.ID)
	expect(t, e, "Ticket existant : <a", "Terminé · ", "fusionné", "Pas le même sujet")
	expectNone(t, e, "Créer un ticket")

	// Cancelled since: the defect is without ticket again.
	s.UpdateTicket(other.ID, func(x *store.Ticket) { x.Archived = true })
	b = foundBlock(t, h, "/tickets/1")
	expect(t, b, `<section class="found">`, "<span>1 signalé · 1 sans ticket</span>")
	e = item(t, b, f.ID)
	expect(t, e, fmt.Sprintf(`<p class="muted">Ticket existant : #%d · Menu coupé · <span class="s failed">annulé</span></p>`, other.ID),
		"Créer un ticket", ">Traiter ici<", ">Écarter<")
	expectNone(t, e, fmt.Sprintf(`href="/tickets/%d"`, other.ID), "Pas le même sujet")

	// Set aside then, the mention stays with the folded description.
	if err := s.SetFindingDismissed(tk.ID, f.ID, true); err != nil {
		t.Fatal(err)
	}
	inOrder(t, item(t, foundBlock(t, h, "/tickets/1"), f.ID), "<details", "Menu coupé · <span", "</details>")
}

func TestUnlinkTheExistingTicket(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := sheet(t, s)
	other, _ := s.CreateTicket(tk.ProjectID, "bug", "Menu coupé", "d")
	f := matched(t, s, tk.ID, other.ID, "Le menu sort")

	for _, path := range []string{
		fmt.Sprintf("/tickets/%d/defauts/%d/rapprochement", other.ID, f.ID),
		"/tickets/1/defauts/999/rapprochement",
		"/tickets/1/defauts/x/rapprochement",
		fmt.Sprintf("/tickets/999/defauts/%d/rapprochement", f.ID),
	} {
		if rec := do(h, "POST", path, nil); rec.Code != 404 {
			t.Error(path, rec.Code)
		}
	}
	if got, _ := s.Finding(f.ID); got.Existing != other.ID {
		t.Fatal("rapprochement retiré par un autre ticket")
	}

	rec := do(h, "POST", unlinkPath(f), url.Values{"partie": {"spec"}, "de": {"kanban"}})
	if want := fmt.Sprintf("/tickets/1?partie=spec&de=kanban#defaut-%d", f.ID); rec.Code != 303 || rec.Header().Get("Location") != want {
		t.Fatal(rec.Code, rec.Header().Get("Location"))
	}
	e := item(t, foundBlock(t, h, "/tickets/1"), f.ID)
	expect(t, e, "Créer un ticket", ">Traiter ici<", ">Écarter<")
	expectNone(t, e, "Ticket existant", "Menu coupé")
	if len(fe.got()) != 0 {
		t.Fatal(fe.got())
	}
}
