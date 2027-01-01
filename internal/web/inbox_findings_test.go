package web_test

import (
	"fmt"
	"html"
	"net/http"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// The non-breaking spaces keep the quotation marks on the line of the words they surround.
const lastChance = "Après la validation de la recette, «\u00a0Traiter ici\u00a0» ne sera plus possible."

func inboxPath(id int64) string { return fmt.Sprintf("/a-traiter?ticket=%d", id) }

// inboxPage is the content of the inbox on a ticket, with its entities decoded.
func inboxPage(t *testing.T, h http.Handler, id int64) string {
	t.Helper()
	rec := do(h, "GET", inboxPath(id), nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	return html.UnescapeString(main(t, rec.Body.String()))
}

// toValidate puts the ticket at a validation, "spec" or "recette", with what is read before it.
func toValidate(t *testing.T, s *store.Store, id int64, kind string) {
	t.Helper()
	step := map[string]string{"spec": "specification", "recette": "recette"}[kind]
	if err := s.PutSection(id, kind, "Texte à valider."); err != nil {
		t.Fatal(err)
	}
	place(t, s, id, step, "validation", "")
}

var validateButtons = map[string]string{"spec": "Valider et lancer le développement</button>", "recette": "Valider la recette</button>"}

func TestInboxShowsOpenDefectsBeforeTheValidation(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, kind, hint string
		paused, last     bool
	}{
		{"spec", "spec", hintRunning, false, false},
		{"recette", "recette", hintValidation, false, true},
		{"recette en pause", "recette", hintRunning, true, true},
	} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		reported(t, s, tk.ID, "revue", "Ancien")
		found := reported(t, s, tk.ID, "revue", "Test instable")
		toValidate(t, s, tk.ID, c.kind)
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = c.paused })
		b := inboxPage(t, h, tk.ID)
		f := found[len(found)-1]
		inOrder(t, b, `<div id="decision" tabindex="-1">`, `<section class="found">`, "Défauts hors de ce ticket <span>2 à décider</span>",
			`<p class="hint">`+c.hint+`</p>`, "Test instable", validateButtons[c.kind])
		e := item(t, b, f.ID)
		expect(t, e, "<h3>Test instable</h3>", `Signalé par : <a href="/tickets/1?partie=revue">Revue</a>, passe 2`,
			"<strong>Test instable</strong>",
			fmt.Sprintf(`<button type="button" id="defaut-%[1]d-creer" data-send="/tickets/1/defauts/%[1]d/ticket?de=a-traiter" data-title="Test instable"`, f.ID),
			fmt.Sprintf(`<form method="post" action="/tickets/1/defauts/%d/ici?de=a-traiter">`, f.ID), ">Traiter ici</button>",
			fmt.Sprintf(`<form method="post" action="/tickets/1/defauts/%d/ecarter?de=a-traiter">`, f.ID), ">Écarter</button>")
		if c.last {
			inOrder(t, b, `<p class="hint last-chance">`+lastChance+`</p>`, `<p class="hint">`)
		} else {
			expectNone(t, b, "last-chance")
		}
		if t.Failed() {
			t.Fatal(c.name)
		}
	}
}

func TestInboxBlockLeavesSettledDefectsOut(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	found := reported(t, s, tk.ID, "revue", "Écarté", "Traité", "Pris", "Libre")
	s.SetFindingDismissed(tk.ID, found[0].ID, true)
	s.TreatFindingHere(tk.ID, found[1].ID, func(*store.Ticket) error { return nil })
	created := ticketFrom(t, s, found[2], "pris")
	other, _ := s.CreateTicket(tk.ProjectID, "bug", "Autre", "d")
	all := matched(t, s, tk.ID, other.ID, "Rapproché")
	toValidate(t, s, tk.ID, "recette")

	b := inboxPage(t, h, tk.ID)
	expect(t, b, "<span>1 à décider</span>", "<h3>Libre</h3>")
	expectNone(t, b, "<h3>Écarté</h3>", "<h3>Traité</h3>", "<h3>Pris</h3>", "<h3>Rapproché</h3>")

	// A cancelled ticket, created or existing, leaves its defect to decide again.
	for _, id := range []int64{created.ID, other.ID} {
		s.UpdateTicket(id, func(x *store.Ticket) { x.Archived = true })
	}
	b = inboxPage(t, h, tk.ID)
	expect(t, b, "<span>3 à décider</span>")
	expect(t, item(t, b, found[2].ID), fmt.Sprintf(`#%d · pris · <span class="s failed">annulé</span>`, created.ID), "Créer un ticket")
	expect(t, item(t, b, all.ID), fmt.Sprintf(`Ticket existant : #%d · Autre · <span class="s failed">annulé</span>`, other.ID), "Créer un ticket")
}

func TestInboxWithoutDefectToDecideIsUnchanged(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"spec", "recette"} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		reported(t, s, tk.ID, "revue")
		toValidate(t, s, tk.ID, kind)
		before := inboxPage(t, h, tk.ID)
		expectNone(t, before, `class="found`, "<dialog")

		found := reported(t, s, tk.ID, "revue", "Un", "Deux")
		s.SetFindingDismissed(tk.ID, found[0].ID, true)
		s.SetFindingDismissed(tk.ID, found[1].ID, true)
		if after := inboxPage(t, h, tk.ID); after != before {
			t.Errorf("%s : le détail a changé :\n%s\n---\n%s", kind, before, after)
		}
	}
}

func TestInboxOtherItemsHaveNoDefectBlock(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, step, state, error string }{
		{"question", "developpement", "question", ""},
		{"proposition", store.StepPropositions, "idle", ""},
		{"arrêté", "revue", "failed", "boum"},
		{"CI", "integration", "cifiles", ""},
		{"sans commit", "integration", "failed", "aucun commit"},
	} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		reported(t, s, tk.ID, "revue", "Un")
		place(t, s, tk.ID, c.step, c.state, "developpeur")
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Error = c.error })
		if c.state == "question" {
			sub, _ := s.CreateSubscription("a", "tok")
			r, _ := s.StartRun(tk.ID, sub.ID, "developpeur", "sonnet")
			s.AskQuestion(tk.ID, r.ID, "Laquelle ?")
		}
		b := inboxPage(t, h, tk.ID)
		expect(t, b, "#1 · ")
		expectNone(t, b, `class="found`, "Défauts hors de ce ticket", "<dialog")
		if t.Failed() {
			t.Fatal(c.name)
		}
	}
}

func TestInboxStalledAuditHasNoDefectBlock(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	tk, _ := s.CreateTicket(1, "bug", "Avec défaut", "d")
	reported(t, s, tk.ID, "revue", "Un")
	toValidate(t, s, tk.ID, "recette")
	a, ok, err := s.CreateAudit(1, false, time.Now())
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	stopAudit(t, s, a.ID)
	body := proposalPage(t, h, fmt.Sprintf("/a-traiter?audit=%d", a.ID))
	wantAll(t, body, "Audit arrêté · newton")
	expectNone(t, body, `class="found`, "<dialog")
}

func TestInboxListAndCounterIgnoreDefects(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	toValidate(t, s, tk.ID, "recette")
	list := func() string {
		t.Helper()
		rec := do(h, "GET", inboxPath(tk.ID), nil)
		b := main(t, rec.Body.String())
		i := strings.Index(b, `<ul class="inbox-list"`)
		j := strings.Index(b[i:], "</ul>")
		expect(t, bar(t, rec.Body.String()), "À traiter · 1")
		return b[i : i+j]
	}
	before := list()
	reported(t, s, tk.ID, "revue", "Un", "Deux")
	if after := list(); after != before {
		t.Fatal(before, after)
	}
}
