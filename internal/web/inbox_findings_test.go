package web_test

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/web"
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
		// Creating several tickets in one go stays on the sheet.
		block := b[strings.Index(b, `<section class="found">`):]
		expectNone(t, block[:strings.Index(block, "</section>")], `type="checkbox"`, "defauts-lot")
		inOrder(t, b, `<div id="decision" tabindex="-1">`, `<section class="found">`, "Défauts hors de ce ticket <span>2 à décider</span>",
			`<p class="hint">`+c.hint+`</p>`, "Test instable", validateButtons[c.kind])
		e := item(t, b, f.ID)
		expect(t, e, "<h3>Test instable</h3>", `Signalé par : <a href="/tickets/1?partie=revue">Revue</a>, passe 2`,
			"<strong>Test instable</strong>",
			fmt.Sprintf(`<button type="button" id="defaut-%[1]d-creer" data-send="/tickets/1/defauts/%[1]d/ticket?de=a-traiter" data-title="Test instable"`, f.ID),
			fmt.Sprintf(`<form method="post" action="/tickets/1/defauts/%d/ici?de=a-traiter">`, f.ID),
			fmt.Sprintf(`<form method="post" action="/tickets/1/defauts/%d/ecarter?de=a-traiter">`, f.ID), ">Écarter</button>")
		// Sending the ticket back at once is confirmed, as on the sheet; elsewhere a single click is enough.
		if c.kind == "recette" && !c.paused {
			inOrder(t, e, fmt.Sprintf(`<details class="treat" id="defaut-%d-ici">`, f.ID), "<summary>Traiter ici</summary>",
				"<p>"+confirmText+"</p>", `name="confirme" value="1"`, ">Renvoyer au développement</button>")
		} else {
			expect(t, e, `<button class="quiet">Traiter ici</button>`)
			expectNone(t, e, "<details", "confirme")
		}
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

// A ticket with a design stops twice in its specification: each stop shows the defects before its validation.
func TestInboxShowsOpenDefectsAtTheStopsOfADesign(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"maquette", "architecture"} {
		h, s := treatApp(t)
		tk := designStop(t, s, kind)
		f := reported(t, s, tk.ID, "revue", "Un")[0]
		b := inboxPage(t, h, tk.ID)
		button := html.UnescapeString(stopTexts[kind].button)
		inOrder(t, b, `<section class="found">`, "<h3>Un</h3>", button+"</button>")
		expect(t, item(t, b, f.ID), `<button class="quiet">Traiter ici</button>`, ">Écarter</button>", "Créer un ticket")
		expect(t, b, "<p class=\"hint\">"+hintRunning+"</p>")
		expectNone(t, b, "last-chance")

		// Fixed here, the ticket stays at its stop.
		before, _ := s.Ticket(tk.ID)
		rec := do(h, "POST", fromInboxPath(treatPath(f)), url.Values{"partie": {""}})
		if want := fmt.Sprintf("/a-traiter?ticket=%d#decision", tk.ID); rec.Code != 303 || rec.Header().Get("Location") != want {
			t.Fatal(kind, rec.Code, rec.Header().Get("Location"), rec.Body.String())
		}
		after, _ := s.Ticket(tk.ID)
		if after.Step != before.Step || after.State != before.State || after.Agent != before.Agent {
			t.Fatalf("%s : ticket déplacé : %+v", kind, after)
		}
		expectNone(t, inboxPage(t, h, tk.ID), `class="found`)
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

func fromInboxPath(path string) string { return path + "?de=a-traiter" }

// accepted sends an action on a defect from the inbox and returns where it leads.
func accepted(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	rec := do(h, "POST", fromInboxPath(path), url.Values{"on": {"1"}, "partie": {""}})
	if rec.Code != 303 {
		t.Fatal(path, rec.Code, rec.Body.String())
	}
	return rec.Header().Get("Location")
}

func TestDismissFromTheInboxComesBackToTheItem(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"spec", "recette"} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		found := reported(t, s, tk.ID, "revue", "Un", "Deux")
		toValidate(t, s, tk.ID, kind)
		if got := accepted(t, h, dismissPath(found[0])); got != "/a-traiter?ticket=1#decision" {
			t.Fatal(kind, got)
		}
		b := inboxPage(t, h, tk.ID)
		expect(t, b, "<span>1 à décider</span>", "<h3>Deux</h3>")
		expectNone(t, b, "<h3>Un</h3>")
		expect(t, item(t, blockText(t, h), found[0].ID), ">écarté<", ">Rétablir</button>")

		// The last defect decided, the item is that of a ticket without defect.
		accepted(t, h, dismissPath(found[1]))
		expectNone(t, inboxPage(t, h, tk.ID), `class="found`, "<dialog")
	}
}

func TestTreatHereFromTheInboxWithoutSendingBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		kind   string
		paused bool
	}{{"spec", false}, {"recette", true}} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		found := reported(t, s, tk.ID, "revue", "Un", "Deux")
		toValidate(t, s, tk.ID, c.kind)
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = c.paused })
		before, _ := s.Ticket(tk.ID)
		if got := accepted(t, h, treatPath(found[0])); got != "/a-traiter?ticket=1#decision" {
			t.Fatal(c.kind, got)
		}
		if f, _ := s.Finding(found[0].ID); !f.Here {
			t.Fatal(c.kind, "défaut non marqué")
		}
		if now, _ := s.Ticket(tk.ID); now.Step != before.Step || now.State != before.State || now.Agent != before.Agent {
			t.Fatalf("%s : ticket déplacé : %+v", c.kind, now)
		}
		b := inboxPage(t, h, tk.ID)
		expect(t, b, "<span>1 à décider</span>", validateButtons[c.kind])
		expectNone(t, b, "<h3>Un</h3>")
	}
}

func TestTreatHereFromTheInboxSendingBack(t *testing.T) {
	t.Parallel()
	for _, other := range []bool{true, false} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		f := reported(t, s, tk.ID, "revue", "Un")[0]
		toValidate(t, s, tk.ID, "recette")
		if other {
			next, _ := s.CreateTicket(tk.ProjectID, "bug", "Le suivant", "d")
			toValidate(t, s, next.ID, "spec")
		}
		rec := do(h, "POST", fromInboxPath(treatPath(f)), confirmed())
		if got := rec.Header().Get("Location"); rec.Code != 303 || got != "/a-traiter" {
			t.Fatal(rec.Code, got, rec.Body.String())
		}
		if now, _ := s.Ticket(tk.ID); now.Step != "developpement" || now.Agent != "developpeur" {
			t.Fatalf("%+v", now)
		}
		b := main(t, do(h, "GET", "/a-traiter", nil).Body.String())
		expectNone(t, b, "Filtre par date")
		if other {
			expect(t, b, "Le suivant", validateButtons["spec"])
		} else {
			expect(t, b, "<h1>Rien ne bloque sur toi</h1>")
		}
	}
}

const unconfirmedWarning = "Le ticket a changé d'état depuis l'affichage de cette fiche. Rien n'a été envoyé : une confirmation est maintenant nécessaire."

// A page which offered a single click, the recette being paused, then sent once the ticket has started again.
func TestTreatHereFromAStaleInboxShowsTheConfirmation(t *testing.T) {
	t.Parallel()
	h, s, tk, found := fillable(t, "Un", "Deux")
	// Another item comes first: the inbox stays on the one of the defect.
	first, _ := s.CreateTicket(tk.ProjectID, "bug", "Un arrêté", "d")
	place(t, s, first.ID, "revue", "failed", "relecteur")
	f := found[1]
	before, _ := s.Ticket(tk.ID)
	defect, _ := s.Finding(f.ID)

	rec := do(h, "POST", fromInboxPath(treatPath(f)), url.Values{"partie": {""}})
	if rec.Code != 422 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	after, _ := s.Ticket(tk.ID)
	if now, _ := s.Finding(f.ID); now != defect || after != before {
		t.Errorf("modifié : %+v %+v", now, after)
	}
	body := html.UnescapeString(rec.Body.String())
	page := main(t, body)
	if n := strings.Count(page, " open data-unconfirmed>"); n != 1 {
		t.Fatal("confirmations ouvertes :", n, page)
	}
	inOrder(t, page, fmt.Sprintf(`<details class="treat" id="defaut-%d-ici" open data-unconfirmed>`, f.ID),
		`<p class="msg warn" role="alert">`+unconfirmedWarning+`</p>`, "<p>"+confirmText+"</p>",
		fmt.Sprintf(`action="%s"`, fromInboxPath(treatPath(f))), `name="confirme" value="1"`, validateButtons["recette"])
	expect(t, body, "data-keep", `data-ecran="a_traiter"`, `data-path="/a-traiter?ticket=1"`)
	expectNone(t, body, `<article id="ticket">`, `class="msg error"`)
}

// The ticket has left the inbox since the page was shown: there is no confirmation to show there.
func TestTreatHereUnconfirmedFromTheInboxOnATicketWhichLeft(t *testing.T) {
	t.Parallel()
	h, s, tk, found := fillable(t, "Un")
	place(t, s, tk.ID, "revue", "idle", "relecteur")
	refusedInInbox(t, h, s, found[0], treatPath(found[0]),
		"Le ticket #1 a changé d'état depuis l'affichage. Rien n'a été envoyé : une confirmation est maintenant nécessaire, ouvre sa fiche pour traiter ce défaut ici.")
}

// The ticket still waits in the inbox, but sending it back is no longer what a click would do.
func TestTreatHereUnconfirmedFromTheInboxOnATicketWhichMovedAgain(t *testing.T) {
	t.Parallel()
	_, s, fe, data := app(t)
	h := web.New(web.Deps{Store: s, Engine: movedOn{fe}, DataDir: data})
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	toValidate(t, s, tk.ID, "spec")
	refusedInInbox(t, h, s, f, treatPath(f),
		"Le ticket a changé d'état depuis l'affichage. Rien n'a été envoyé : clique de nouveau sur « Traiter ici ».")
}

// refusedInInbox expects the inbox, with the reason why the action was refused, and nothing changed.
func refusedInInbox(t *testing.T, h http.Handler, s *store.Store, f store.Finding, path, want string) {
	t.Helper()
	before, _ := s.Ticket(f.TicketID)
	found, _ := s.Finding(f.ID)
	rec := do(h, "POST", fromInboxPath(path), url.Values{"on": {"1"}})
	body := html.UnescapeString(rec.Body.String())
	if rec.Code != 422 {
		t.Fatal(path, want, rec.Code, body)
	}
	expect(t, body, `<p class="msg error" role="alert">`+want+`</p>`, `data-ecran="a_traiter"`, "data-keep")
	expectNone(t, body, `<article id="ticket">`)
	now, _ := s.Finding(f.ID)
	if after, _ := s.Ticket(f.TicketID); now != found || after != before {
		t.Errorf("%s : modifié : %+v %+v", want, now, after)
	}
}

func TestActionsRefusedInTheInbox(t *testing.T) {
	t.Parallel()
	cancel := func(s *store.Store, tk store.Ticket, _ store.Finding) {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	}
	taken := func(s *store.Store, _ store.Ticket, f store.Finding) { ticketFrom(t, s, f, "pris") }
	here := func(s *store.Store, tk store.Ticket, f store.Finding) {
		s.TreatFindingHere(tk.ID, f.ID, func(*store.Ticket) error { return nil })
	}
	for _, c := range []struct {
		path func(store.Finding) string
		do   func(s *store.Store, tk store.Ticket, f store.Finding)
		want string
	}{
		{treatPath, func(s *store.Store, tk store.Ticket, _ store.Finding) { place(t, s, tk.ID, "integration", "ci", "") },
			"Ce ticket est déjà en intégration : le défaut ne peut plus y être traité. Crée un ticket."},
		{treatPath, func(s *store.Store, tk store.Ticket, _ store.Finding) { place(t, s, tk.ID, "termine", "idle", "") },
			"Ce ticket est terminé : le défaut ne peut plus y être traité. Crée un ticket."},
		{treatPath, cancel, "Ce ticket est annulé : le défaut ne peut plus y être traité."},
		{treatPath, func(s *store.Store, tk store.Ticket, f store.Finding) { s.SetFindingDismissed(tk.ID, f.ID, true) },
			"Ce défaut a été écarté : rétablis-le pour le traiter ici."},
		{treatPath, taken, "Ce défaut a déjà un ticket : il ne peut pas être traité ici."},
		{treatPath, here, "Ce défaut est déjà à traiter dans ce ticket."},
		{dismissPath, taken, "Ce défaut a déjà un ticket : il ne peut pas être écarté."},
		{dismissPath, here, "Ce défaut est déjà traité dans ce ticket : il ne peut pas être écarté."},
		{dismissPath, cancel, "Ce ticket est annulé : le défaut ne peut plus être écarté."},
	} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		f := reported(t, s, tk.ID, "revue", "Un")[0]
		toValidate(t, s, tk.ID, "recette")
		c.do(s, tk, f)
		refusedInInbox(t, h, s, f, c.path(f), c.want)
	}
}

// A cancelled ticket stays unknown to the sheet, and to the inbox for a defect which is not its own.
func TestDismissOfACancelledTicketElsewhere(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	for _, path := range []string{
		dismissPath(f), fromInboxPath("/tickets/999/defauts/1/ecarter"), fromInboxPath("/tickets/1/defauts/999/ecarter"),
	} {
		if rec := do(h, "POST", path, url.Values{"on": {"1"}}); rec.Code != 404 {
			t.Error(path, rec.Code)
		}
	}
}

// fillable is the recette of a ticket with the defects named, ready to have tickets created from them.
func fillable(t *testing.T, titles ...string) (http.Handler, *store.Store, store.Ticket, []store.Finding) {
	t.Helper()
	h, s := treatApp(t)
	tk := sheet(t, s)
	found := reported(t, s, tk.ID, "revue", titles...)
	toValidate(t, s, tk.ID, "recette")
	return h, s, tk, found
}

func TestCreationFromTheInboxComesBackToTheItem(t *testing.T) {
	t.Parallel()
	h, s, tk, found := fillable(t, "Un", "Deux")
	expect(t, window(t, inboxPage(t, h, tk.ID)), "Créer le ticket")
	rec := postMultipart(h, fromInboxPath(createPath(found[0])), okForm, nil)
	if rec.Code != 303 || rec.Header().Get("Location") != "/a-traiter?ticket=1#decision" {
		t.Fatal(rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	f, _ := s.Finding(found[0].ID)
	source, err := s.SourceTicket(f.Created)
	if f.Created == 0 || err != nil || source.ID != tk.ID {
		t.Fatal(f, source, err)
	}
	b := inboxPage(t, h, tk.ID)
	expect(t, b, "<span>1 à décider</span>")
	expectNone(t, b, "<h3>Un</h3>")
}

func TestCreationRefusedInTheInbox(t *testing.T) {
	t.Parallel()
	h, s, _, found := fillable(t, "Un")
	// Another item comes first: the refusal stays on the one of the defect.
	first, _ := s.CreateTicket(1, "bug", "Un arrêté", "d")
	place(t, s, first.ID, "revue", "failed", "relecteur")
	f := found[0]
	rec := postMultipart(h, fromInboxPath(createPath(f)), url.Values{"kind": {"feature"}, "title": {" "}, "description": {"Ma saisie"}}, nil)
	if rec.Code != 422 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	expect(t, rec.Body.String(), "data-keep", `data-path="/a-traiter?ticket=1"`, `data-ecran="a_traiter"`)
	w := window(t, html.UnescapeString(main(t, rec.Body.String())))
	expect(t, w, `aria-labelledby="nouveau-ticket-titre" data-open>`, "Le titre du ticket est obligatoire.", ">Ma saisie</textarea>",
		`<option value="feature">`, fmt.Sprintf(`action="%s"`, fromInboxPath(createPath(f))),
		fmt.Sprintf(`data-ouvreur="defaut-%d-creer"`, f.ID), "<span data-defect-part>Revue</span>", "<b>#1</b>")
	expectNone(t, w, "data-relire")
	if all, _ := s.TicketsByProject(1); len(all) != 2 {
		t.Fatal(all)
	}
}

func TestOversizedCreationFromTheInbox(t *testing.T) {
	t.Parallel()
	h, _, _, found := fillable(t, "Un")
	req := httptest.NewRequest("POST", fromInboxPath(createPath(found[0])), tooBig{})
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	req.Host = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 422 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	expect(t, rec.Body.String(), `data-ecran="a_traiter"`)
	expect(t, window(t, rec.Body.String()), "trop volumineux", fmt.Sprintf(`action="%s"`, fromInboxPath(createPath(found[0]))), "data-open")
}

func TestCreationOfADecidedDefectFromTheInbox(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		do   func(s *store.Store, f store.Finding)
		want string
	}{
		{func(s *store.Store, f store.Finding) { ticketFrom(t, s, f, "pris") }, "Ce défaut a déjà un ticket : aucun autre n'a été créé."},
		{func(s *store.Store, f store.Finding) { s.SetFindingDismissed(f.TicketID, f.ID, true) },
			"Ce défaut a été écarté : rétablissez-le pour créer un ticket."},
		{func(s *store.Store, f store.Finding) {
			s.TreatFindingHere(f.TicketID, f.ID, func(*store.Ticket) error { return nil })
		}, "Ce défaut est déjà traité dans ce ticket : aucun ticket n'a été créé."},
	} {
		h, s, _, found := fillable(t, "Un")
		c.do(s, found[0])
		before, _ := s.TicketsByProject(1)
		rec := postMultipart(h, fromInboxPath(createPath(found[0])), okForm, nil)
		after, _ := s.TicketsByProject(1)
		if rec.Code != 422 || len(after) != len(before) {
			t.Fatal(c.want, rec.Code, len(before), len(after))
		}
		body := html.UnescapeString(rec.Body.String())
		expect(t, window(t, body), c.want, ">Voir la capture.</textarea>", "data-open")
		expectNone(t, body, `class="found`)
	}
}

// The ticket has left the inbox meanwhile: the window, filled for its defect, is not kept for the item shown instead.
func TestCreationRefusedOnATicketWhichLeft(t *testing.T) {
	t.Parallel()
	for _, other := range []bool{true, false} {
		h, s, tk, found := fillable(t, "Un")
		if other {
			next, _ := s.CreateTicket(tk.ProjectID, "bug", "Le suivant", "d")
			toValidate(t, s, next.ID, "spec")
		}
		place(t, s, tk.ID, "integration", "ci", "")
		rec := postMultipart(h, fromInboxPath(createPath(found[0])), url.Values{"kind": {"bug"}, "title": {""}}, nil)
		if rec.Code != 422 {
			t.Fatal(rec.Code, rec.Body.String())
		}
		expect(t, window(t, html.UnescapeString(rec.Body.String())), " data-relire", "data-open", "<b>#1</b>",
			"Le titre du ticket est obligatoire.")
	}
}

func TestCreationFromTheInboxForACancelledTicket(t *testing.T) {
	t.Parallel()
	h, s, tk, found := fillable(t, "Un")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	refusedInInbox(t, h, s, found[0], createPath(found[0]), "Ce ticket est annulé : aucun ticket n'a été créé.")
	// The only ticket is cancelled, and none was created.
	if all, _ := s.TicketsByProject(1); len(all) != 0 {
		t.Fatal(all)
	}
	if rec := postMultipart(h, createPath(found[0]), okForm, nil); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

// The origin in the address leaves the usage parameter alone: a decision taken in the inbox is counted there.
func TestDecisionsFromTheInboxAreCountedThere(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	tk := sheet(t, s)
	found := reported(t, s, tk.ID, "revue", "Un", "Deux", "Trois")
	toValidate(t, s, tk.ID, "recette")
	const journey = "&_u=0123456789abcdef.4.2.a_traiter"
	send := func(path string, form url.Values, want int) {
		t.Helper()
		if rec := doAs(h, "POST", fromInboxPath(path)+journey, form, nav); rec.Code != want {
			t.Fatal(path, rec.Code, rec.Body.String())
		}
	}
	send(treatPath(found[0]), confirmed(), 303)
	send(dismissPath(found[1]), url.Values{"on": {"1"}}, 303)
	if rec := postMultipart(h, fromInboxPath(createPath(found[2]))+journey, okForm, nil, nav); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	// Refused: the defect has its ticket.
	send(dismissPath(found[2]), url.Values{"on": {"1"}}, 422)
	rows := sink.all()
	want := []struct{ action, result string }{
		{store.ActTraiterDefautIci, store.UsageAcceptee}, {store.ActEcarterDefaut, store.UsageAcceptee},
		{store.ActCreerTicket, store.UsageAcceptee}, {store.ActEcarterDefaut, store.UsageRefusee},
	}
	if len(rows) != len(want) {
		t.Fatalf("%+v", rows)
	}
	for i, w := range want {
		if r := rows[i]; r.Action != w.action || r.Result != w.result || r.Screen != "a_traiter" || r.TicketID != tk.ID {
			t.Errorf("%+v, attendu %+v", r, w)
		}
	}
}

func TestValidationDoesNotWaitForTheDefects(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"spec", "recette"} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		found := reported(t, s, tk.ID, "revue", "Un")
		toValidate(t, s, tk.ID, kind)
		rec := do(h, "POST", "/tickets/1/valider", url.Values{"retour": {"/a-traiter"}})
		if rec.Code != 303 || rec.Header().Get("Location") != "/a-traiter" {
			t.Fatal(kind, rec.Code, rec.Header().Get("Location"), rec.Body.String())
		}
		if now, _ := s.Ticket(tk.ID); now.State == "validation" {
			t.Fatalf("%s : non validé : %+v", kind, now)
		}
		if f, _ := s.Finding(found[0].ID); f.Dismissed || f.Here || f.Created != 0 {
			t.Fatalf("%s : %+v", kind, f)
		}
		expect(t, item(t, blockText(t, h), found[0].ID), "Créer un ticket", ">Écarter<")
	}
}
