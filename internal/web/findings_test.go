package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/store"
)

// reported records findings titled as given on a part of the ticket, and returns every finding of the ticket.
func reported(t *testing.T, s *store.Store, ticketID int64, part string, titles ...string) []store.Finding {
	t.Helper()
	var list []store.Finding
	for _, title := range titles {
		list = append(list, store.Finding{Title: title, Description: "Constaté dans **" + title + "**."})
	}
	if err := s.PutPart(ticketID, part, "Texte de "+part, false, list); err != nil {
		t.Fatal(err)
	}
	found, err := s.Findings(ticketID)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func ticketFrom(t *testing.T, s *store.Store, f store.Finding, title string) store.Ticket {
	t.Helper()
	tk, err := s.CreateTicketFromFinding(1, f.ID, 0, false, "bug", title, "d", nil)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// foundBlock is the block of the defects in a sheet, "" if the sheet has none.
func foundBlock(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	rec := do(h, "GET", path, nil)
	if rec.Code != 200 {
		t.Fatal(path, rec.Code)
	}
	body := main(t, rec.Body.String())
	i := strings.Index(body, `<section class="found`)
	if i < 0 {
		return ""
	}
	j := strings.Index(body[i:], "</section>")
	return body[i : i+j]
}

// item is the entry of one defect in the block.
func item(t *testing.T, block string, id int64) string {
	t.Helper()
	i := strings.Index(block, fmt.Sprintf(`id="defaut-%d"`, id))
	if i < 0 {
		t.Fatalf("défaut %d absent :\n%s", id, block)
	}
	j := strings.Index(block[i:], "</li>")
	return block[i : i+j]
}

func expect(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(body, s) {
			t.Errorf("%q absent :\n%s", s, body)
		}
	}
}

func expectNone(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, s := range unwanted {
		if strings.Contains(body, s) {
			t.Errorf("%q présent :\n%s", s, body)
		}
	}
}

func TestSheetWithoutFindingHasNoBlock(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "developpement", "À signaler, hors de ce ticket : un test instable.")
	if b := foundBlock(t, h, "/tickets/1"); b != "" {
		t.Fatal(b)
	}
}

func TestSheetShowsFindingsOnEveryTab(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "spec", "Spec")
	f := reported(t, s, tk.ID, "developpement", "Test instable")[0]
	for _, step := range []string{"developpement", "termine"} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = step })
		for _, path := range []string{"/tickets/1", "/tickets/1?partie=spec", "/tickets/1?partie=developpement", "/tickets/1?partie=recette"} {
			e := item(t, foundBlock(t, h, path), f.ID)
			expect(t, e, "<h3>Test instable</h3>", `href="/tickets/1?partie=developpement">Développement</a>`,
				"<strong>Test instable</strong>",
				fmt.Sprintf(`<button type="button" id="defaut-%[1]d-creer" data-send="/tickets/1/defauts/%[1]d/ticket" data-title="Test instable" data-description="Constaté dans **Test instable**." data-part="Développement">Créer un ticket</button>`, f.ID))
			expectNone(t, e, "passe 1")
		}
	}
	// The block stands between the request and the tabs, and keeps where the sheet was opened from.
	body := main(t, do(h, "GET", "/tickets/1?de=kanban", nil).Body.String())
	inOrder(t, body, `class="request"`, `<section class="found"`, `href="/tickets/1?partie=developpement&amp;de=kanban">Développement</a>`,
		`<nav class="tabs"`)
}

func TestFindingNamesItsPassWhenThePartHasSeveral(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	reported(t, s, tk.ID, "revue", "Un")
	found := reported(t, s, tk.ID, "revue", "Deux")
	b := foundBlock(t, h, "/tickets/1")
	expect(t, item(t, b, found[0].ID), "Revue</a>, passe 1")
	expect(t, item(t, b, found[1].ID), "Revue</a>, passe 2")
}

func TestFindingStates(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	found := reported(t, s, tk.ID, "revue", "Libre", "Pris", "Annulé")
	taken := ticketFrom(t, s, found[1], "Ticket du pris")
	gone := ticketFrom(t, s, found[2], "Ticket annulé ensuite")
	s.UpdateTicket(gone.ID, func(x *store.Ticket) { x.Archived = true })
	b := foundBlock(t, h, "/tickets/1")
	expect(t, b, `<section class="found">`, "<span>3 signalés · 2 sans ticket</span>")

	free := item(t, b, found[0].ID)
	expect(t, free, "Créer un ticket")
	expectNone(t, free, "Ticket créé", "annulé")

	e := item(t, b, found[1].ID)
	expect(t, e, fmt.Sprintf(`Ticket créé : <a href="/tickets/%d">#%d · Ticket du pris</a>`, taken.ID, taken.ID),
		`Backlog · <span class="s ">en attente</span>`)
	expectNone(t, e, "Créer un ticket")

	e = item(t, b, found[2].ID)
	expect(t, e, fmt.Sprintf(`#%d · Ticket annulé ensuite · <span class="s failed">annulé</span>`, gone.ID), "Créer un ticket")
	expectNone(t, e, fmt.Sprintf(`href="/tickets/%d"`, gone.ID), "Ticket créé")

	s.UpdateTicket(taken.ID, func(x *store.Ticket) { x.Step = "termine" })
	expect(t, item(t, foundBlock(t, h, "/tickets/1"), found[1].ID), `Terminé · <span class="s run">fusionné</span>`)
}

func TestDismissedFindingIsFolded(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	found := reported(t, s, tk.ID, "revue", "Doublon", "Ancien")
	gone := ticketFrom(t, s, found[1], "Abandonné")
	s.UpdateTicket(gone.ID, func(x *store.Ticket) { x.Archived = true })
	for _, f := range found {
		if err := s.SetFindingDismissed(tk.ID, f.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	b := foundBlock(t, h, "/tickets/1")
	expect(t, b, `<section class="found all-done">`, "<span>2 signalés · rien à traiter · 2 écartés</span>")
	for i, f := range found {
		e := item(t, b, f.ID)
		expect(t, e, `class="dismissed"`, `<span class="badge">écarté</span>`, "<h3>"+f.Title+"</h3>", "Revue</a>")
		expectNone(t, e, "Créer un ticket")
		// The description is only inside a closed details, which the live update can keep open.
		inOrder(t, e, fmt.Sprintf(`<details id="defaut-%d-description">`, f.ID), "<summary>Voir la description</summary>",
			"<strong>"+f.Title+"</strong>", "</details>")
		if mention := "Abandonné · <span"; strings.Contains(e, mention) != (i == 1) {
			t.Errorf("mention du ticket annulé : %s", e)
		} else if i == 1 {
			inOrder(t, e, "<details", mention, "</details>")
		}
	}
}

func TestFindingsHeading(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		n, taken, dismissed int
		want                string
		done                bool
	}{
		{1, 0, 0, "1 signalé · 1 sans ticket", false},
		{3, 0, 1, "3 signalés · 2 sans ticket · 1 écarté", false},
		{3, 1, 2, "3 signalés · rien à traiter · 2 écartés", true},
		{1, 0, 1, "1 signalé · rien à traiter · 1 écarté", true},
		{2, 2, 0, "2 signalés · tous ont un ticket", true},
		{1, 1, 0, "1 signalé · il a un ticket", true},
	} {
		h, s, _, _ := app(t)
		tk := sheet(t, s)
		found := reported(t, s, tk.ID, "revue", []string{"a", "b", "c"}[:c.n]...)
		for i, f := range found {
			switch {
			case i < c.taken:
				ticketFrom(t, s, f, "pris")
			case i < c.taken+c.dismissed:
				s.SetFindingDismissed(tk.ID, f.ID, true)
			}
		}
		class := `<section class="found">`
		if c.done {
			class = `<section class="found all-done">`
		}
		expect(t, foundBlock(t, h, "/tickets/1"), "<span>"+c.want+"</span>", class)
	}
}

func TestFindingTextIsEscaped(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	if err := s.PutPart(tk.ID, "revue", "t", false, []store.Finding{{
		Title:       `<img src=x onerror=a()> "guillemet"`,
		Description: "\"><script>alert(1)</script>\n\nligne",
	}}); err != nil {
		t.Fatal(err)
	}
	b := foundBlock(t, h, "/tickets/1")
	expect(t, b, "<h3>&lt;img src=x onerror=a()&gt; &#34;guillemet&#34;</h3>",
		`data-title="&lt;img src=x onerror=a()&gt; &#34;guillemet&#34;"`,
		"data-description=\"&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;\n\nligne\"")
	expectNone(t, b, "<img", "<script")
}

func dismissPath(f store.Finding) string {
	return fmt.Sprintf("/tickets/%d/defauts/%d/ecarter", f.TicketID, f.ID)
}

func TestDismissAndRestoreFromTheSheet(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"developpement", "termine"} {
		h, s, fe, _ := app(t)
		tk := sheet(t, s)
		found := reported(t, s, tk.ID, "revue", "Doublon", "Doublon")
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = step })
		f := found[0]
		form := fmt.Sprintf(`<form method="post" action="%s">`, dismissPath(f))

		b := foundBlock(t, h, "/tickets/1?partie=spec&de=kanban")
		e := item(t, b, f.ID)
		expect(t, e, "Créer un ticket", form, `name="on" value="1"`, `name="partie" value="spec"`,
			`name="de" value="kanban"`, `<button class="quiet">Écarter</button>`)
		expectNone(t, e, "Rétablir")

		rec := do(h, "POST", dismissPath(f), url.Values{"on": {"1"}, "partie": {"spec"}, "de": {"kanban"}})
		if want := fmt.Sprintf("/tickets/1?partie=spec&de=kanban#defaut-%d", f.ID); rec.Code != 303 || rec.Header().Get("Location") != want {
			t.Fatal(step, rec.Code, rec.Header().Get("Location"))
		}
		b = foundBlock(t, h, "/tickets/1")
		e = item(t, b, f.ID)
		expect(t, e, `class="dismissed"`, form, `name="on" value="0"`,
			fmt.Sprintf(`<button class="quiet" id="defaut-%d-retablir">Rétablir</button>`, f.ID))
		expectNone(t, e, "Créer un ticket", ">Écarter<", `name="de"`)
		expectNone(t, item(t, b, found[1].ID), "écarté", "Rétablir")

		rec = do(h, "POST", dismissPath(f), url.Values{"on": {"0"}})
		if want := fmt.Sprintf("/tickets/1#defaut-%d", f.ID); rec.Code != 303 || rec.Header().Get("Location") != want {
			t.Fatal(step, rec.Code, rec.Header().Get("Location"))
		}
		expect(t, item(t, foundBlock(t, h, "/tickets/1"), f.ID), "Créer un ticket", ">Écarter<")
		if all, _ := s.TicketsByProject(1); len(all) != 1 || len(fe.got()) != 0 {
			t.Fatal(all, fe.got())
		}
	}
}

func TestDismissButtonFollowsTheTicket(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	found := reported(t, s, tk.ID, "revue", "Pris", "Annulé")
	ticketFrom(t, s, found[0], "En cours")
	gone := ticketFrom(t, s, found[1], "Abandonné")
	s.UpdateTicket(gone.ID, func(x *store.Ticket) { x.Archived = true })
	b := foundBlock(t, h, "/tickets/1")
	expectNone(t, item(t, b, found[0].ID), "Écarter", "Rétablir", "<form")
	expect(t, item(t, b, found[1].ID), "Créer un ticket", ">Écarter<")
}

func TestDismissRefused(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]

	// An unknown tab is not carried over.
	rec := do(h, "POST", dismissPath(f), url.Values{"on": {"1"}, "partie": {"x\"#"}, "de": {"ailleurs"}})
	if want := fmt.Sprintf("/tickets/1#defaut-%d", f.ID); rec.Code != 303 || rec.Header().Get("Location") != want {
		t.Fatal(rec.Code, rec.Header().Get("Location"))
	}
	rec = do(h, "POST", dismissPath(f), url.Values{"on": {"oui"}})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "Valeur invalide.") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if got, _ := s.Finding(f.ID); !got.Dismissed {
		t.Fatal("état changé par une valeur invalide")
	}

	// A stale page sets aside a defect which has got a ticket since.
	s.SetFindingDismissed(tk.ID, f.ID, false)
	ticketFrom(t, s, f, "pris")
	rec = do(h, "POST", dismissPath(f), url.Values{"on": {"1"}, "partie": {"revue"}})
	body := rec.Body.String()
	if rec.Code != 422 || !strings.Contains(body, "Ce défaut a déjà un ticket : il ne peut pas être écarté.") ||
		!strings.Contains(body, `data-path="/tickets/1?partie=revue"`) {
		t.Fatal(rec.Code, body)
	}

	other, _ := s.CreateTicket(1, "bug", "autre", "d")
	for _, path := range []string{
		fmt.Sprintf("/tickets/%d/defauts/%d/ecarter", other.ID, f.ID),
		"/tickets/1/defauts/999/ecarter",
		"/tickets/1/defauts/x/ecarter",
		fmt.Sprintf("/tickets/999/defauts/%d/ecarter", f.ID),
	} {
		if rec := do(h, "POST", path, url.Values{"on": {"1"}}); rec.Code != 404 {
			t.Error(path, rec.Code)
		}
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	if rec := do(h, "POST", dismissPath(f), url.Values{"on": {"0"}}); rec.Code != 404 {
		t.Fatal("ticket annulé :", rec.Code)
	}
}

func createPath(f store.Finding) string {
	return fmt.Sprintf("/tickets/%d/defauts/%d/ticket", f.TicketID, f.ID)
}

// window is the « Nouveau ticket » window of a page.
func window(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `<dialog id="nouveau-ticket"`)
	if i < 0 {
		t.Fatal("modale absente :\n" + body)
	}
	j := strings.Index(body[i:], "</dialog>")
	return body[i : i+j]
}

func TestSheetHoldsTheCreationWindow(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	if body := do(h, "GET", "/tickets/1", nil).Body.String(); strings.Contains(body, `<dialog id="nouveau-ticket"`) {
		t.Fatal("modale sans défaut")
	}
	reported(t, s, tk.ID, "revue", "Un")
	w := window(t, main(t, do(h, "GET", "/tickets/1?partie=spec&de=kanban", nil).Body.String()))
	expect(t, w, `<dialog id="nouveau-ticket" aria-labelledby="nouveau-ticket-titre">`, `enctype="multipart/form-data"`,
		`name="partie" value="spec"`, `name="de" value="kanban"`, `rows="8"`, `name="parent"`, `name="prio"`,
		`type="file" name="pieces" multiple`, `name="autonome"`,
		`Depuis un défaut signalé dans <b>#1</b> (<span data-defect-part></span>). Le ticket créé l'indiquera.`)
	kanban := window(t, do(h, "GET", "/projets/1", nil).Body.String())
	expect(t, kanban, `action="/projets/1/tickets"`, `rows="5"`)
	expectNone(t, kanban, "Depuis un défaut", `name="partie"`)
}

func TestCreateTicketFromTheSheet(t *testing.T) {
	t.Parallel()
	h, s, _, data := app(t)
	tk := sheet(t, s)
	parent, _ := s.CreateTicket(1, "feature", "Parent", "d")
	f := reported(t, s, tk.ID, "revue", "Test instable")[0]
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = "termine" })
	rec := postMultipart(h, createPath(f), url.Values{
		"kind": {"bug"}, "title": {"Titre corrigé"}, "description": {"Texte corrigé"}, "prio": {"1"},
		"parent": {fmt.Sprint(parent.ID)}, "autonome": {"1"}, "autonome_defaut": {"0"},
		"partie": {"revue"}, "de": {"kanban"},
	}, []part{{"log.txt", []byte("boom")}})
	if want := fmt.Sprintf("/tickets/1?partie=revue&de=kanban#defaut-%d", f.ID); rec.Code != 303 || rec.Header().Get("Location") != want {
		t.Fatal(rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	found, _ := s.Finding(f.ID)
	got, err := s.Ticket(found.Created)
	if err != nil || got.Title != "Titre corrigé" || got.Description != "Texte corrigé" || got.Kind != "bug" || !got.Prio ||
		got.Parent != parent.ID || got.Autonomous == nil || !*got.Autonomous || got.Step != "backlog" {
		t.Fatalf("%v %+v", err, got)
	}
	if b, err := os.ReadFile(filepath.Join(data, "pieces", fmt.Sprint(got.ID), "utilisateur", "log.txt")); err != nil || string(b) != "boom" {
		t.Fatal(err, string(b))
	}
}

func TestRefusedCreationKeepsTheDefect(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	found := reported(t, s, tk.ID, "developpement", "Un", "Deux")
	f := found[1]
	fields := url.Values{"kind": {"feature"}, "title": {" "}, "description": {"Ma saisie"}, "partie": {"spec"}, "de": {"kanban"}}
	rec := postMultipart(h, createPath(f), fields, nil)
	if rec.Code != 422 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	body := main(t, rec.Body.String())
	expect(t, rec.Body.String(), "data-keep", `data-path="/tickets/1?partie=spec&amp;de=kanban"`)
	w := window(t, body)
	expect(t, w, `aria-labelledby="nouveau-ticket-titre" data-open>`, "Le titre du ticket est obligatoire.", ">Ma saisie</textarea>",
		`<option value="feature">`, fmt.Sprintf(`action="%s"`, createPath(f)), fmt.Sprintf(`data-ouvreur="defaut-%d-creer"`, f.ID),
		"<span data-defect-part>Développement</span>", `name="partie" value="spec"`, `name="de" value="kanban"`)

	fields.Set("title", "Cette fois")
	if rec := postMultipart(h, createPath(f), fields, nil); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
	if got, _ := s.Finding(f.ID); got.Created == 0 {
		t.Fatal("défaut sans ticket")
	}
	if got, _ := s.Finding(found[0].ID); got.Created != 0 {
		t.Fatal("autre défaut marqué")
	}

	// The same window sent twice creates one ticket.
	before, _ := s.TicketsByProject(1)
	rec = postMultipart(h, createPath(f), fields, nil)
	after, _ := s.TicketsByProject(1)
	if rec.Code != 422 || len(after) != len(before) {
		t.Fatal(rec.Code, len(before), len(after))
	}
	expect(t, window(t, rec.Body.String()), "Ce défaut a déjà un ticket : aucun autre n&#39;a été créé.", ">Ma saisie</textarea>")
}

// tooBig is a request body which fails as one over the limit does.
type tooBig struct{}

func (tooBig) Read([]byte) (int, error) { return 0, &http.MaxBytesError{} }

func TestOversizedCreationKeepsTheDefect(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	// Nothing of the form can be read: the defect is still named by the address.
	req := httptest.NewRequest("POST", createPath(f), tooBig{})
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	req.Host = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 422 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	expect(t, window(t, rec.Body.String()), "trop volumineux", fmt.Sprintf(`action="%s"`, createPath(f)), "data-open")
}

func TestCreationForADismissedDefect(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	s.SetFindingDismissed(tk.ID, f.ID, true)
	rec := do(h, "POST", createPath(f), okForm)
	if all, _ := s.TicketsByProject(1); rec.Code != 422 || len(all) != 1 {
		t.Fatal(rec.Code, all)
	}
	expect(t, window(t, rec.Body.String()), "Ce défaut a été écarté : rétablissez-le pour créer un ticket.",
		">Voir la capture.</textarea>", `value="Bouton cassé"`, fmt.Sprintf(`data-ouvreur="defaut-%d-retablir"`, f.ID))
	do(h, "POST", dismissPath(f), url.Values{"on": {"0"}})
	if rec := do(h, "POST", createPath(f), okForm); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
}

func TestCreationFromAnUnknownDefect(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	other, _ := s.CreateTicket(1, "bug", "autre", "d")
	for _, path := range []string{
		fmt.Sprintf("/tickets/%d/defauts/%d/ticket", other.ID, f.ID),
		"/tickets/1/defauts/999/ticket",
		"/tickets/1/defauts/x/ticket",
		fmt.Sprintf("/tickets/999/defauts/%d/ticket", f.ID),
	} {
		if rec := do(h, "POST", path, okForm); rec.Code != 404 {
			t.Error(path, rec.Code)
		}
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	if rec := do(h, "POST", createPath(f), okForm); rec.Code != 404 {
		t.Fatal("origine annulée :", rec.Code)
	}
}

func TestCreationFromADefectIsMeasuredOnItsOrigin(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	if rec := doAs(h, "POST", createPath(f), okForm, nav); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
	rows := sink.all()
	if len(rows) != 1 || rows[0].Action != store.ActCreerTicket || rows[0].Screen != store.ScreenFiche || rows[0].TicketID != tk.ID {
		t.Fatalf("%+v", rows)
	}
}

// head is what a sheet shows above its original request.
func head(t *testing.T, h http.Handler, id int64) string {
	t.Helper()
	rec := do(h, "GET", fmt.Sprintf("/tickets/%d", id), nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	body := main(t, rec.Body.String())
	return body[:strings.Index(body, `class="request"`)]
}

func TestSheetNamesItsSourceTicket(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	parent, _ := s.CreateTicket(1, "feature", "Le parent", "d")
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	created, err := s.CreateTicketFromFinding(1, f.ID, parent.ID, false, "bug", "Né du défaut", "d", nil)
	if err != nil {
		t.Fatal(err)
	}

	link := fmt.Sprintf(`<p class="origin">Ticket d'origine : <a href="/tickets/%d">#%d · Filtre par date</a></p>`, tk.ID, tk.ID)
	b := head(t, h, created.ID)
	expect(t, b, link, fmt.Sprintf(`Ticket parent : <a href="/tickets/%d">#%d · Le parent</a>`, parent.ID, parent.ID))
	expectNone(t, head(t, h, parent.ID), "Ticket d'origine")
	expectNone(t, head(t, h, tk.ID), "Ticket d'origine")

	// Once cancelled, the source is still named, without a link.
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
	b = head(t, h, created.ID)
	expect(t, b, fmt.Sprintf(`<p class="origin">Ticket d'origine : #%d · Filtre par date · annulé</p>`, tk.ID))
	expectNone(t, b, fmt.Sprintf(`href="/tickets/%d"`, tk.ID))
}

func TestCreatedTicketDoesNotWaitForItsSource(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	created := ticketFrom(t, s, f, "Né du défaut")
	if created.WaitsParent || created.Parent != 0 {
		t.Fatalf("%+v", created)
	}
	b := head(t, h, created.ID)
	expect(t, b, "Ticket d'origine")
	expectNone(t, b, "Ticket parent")
}
