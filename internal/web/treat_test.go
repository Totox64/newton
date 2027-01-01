package web_test

import (
	"fmt"
	"html"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// treatApp is app with the real engine, never started: its actions really change the ticket.
func treatApp(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return web.New(web.Deps{Store: s, Engine: engine.New(engine.Deps{Store: s, DataDir: data}), DataDir: data}), s
}

func treatPath(f store.Finding) string {
	return fmt.Sprintf("/tickets/%d/defauts/%d/ici", f.TicketID, f.ID)
}

// place puts the ticket at a step and a state.
func place(t *testing.T, s *store.Store, id int64, step, state, agent string) {
	t.Helper()
	if _, err := s.UpdateTicket(id, func(x *store.Ticket) { x.Step, x.State, x.Agent = step, state, agent }); err != nil {
		t.Fatal(err)
	}
}

const (
	hintRunning    = "« Traiter ici » ajoute la correction du défaut à ce ticket, sans interrompre l'agent en cours. Ce choix ne s'annule pas."
	hintValidation = "« Traiter ici » renvoie tout de suite ce ticket au Développeur, puis il repasse par la revue et la recette. Ce choix ne s'annule pas."
)

// blockText is the block of the defects of the first sheet, with its entities decoded.
func blockText(t *testing.T, h http.Handler) string {
	t.Helper()
	return html.UnescapeString(foundBlock(t, h, "/tickets/1"))
}

const confirmText = "Le ticket retourne tout de suite au développement, puis il repasse par la revue et la recette. Ce choix ne s'annule pas."

// confirmation is the closed confirmation of « Traiter ici » of a defect, up to its form.
func confirmation(f store.Finding) []string {
	return []string{fmt.Sprintf(`<details class="treat" id="defaut-%d-ici">`, f.ID), `<summary>Traiter ici</summary>`,
		`<div class="confirm">`, "<p>" + confirmText + "</p>", fmt.Sprintf(`<form method="post" action="%s">`, treatPath(f)),
		`name="partie"`, `<input type="hidden" name="confirme" value="1">`,
		`<button class="danger">Renvoyer au développement</button>`, "</details>"}
}

func TestTreatHereButtonFollowsTheStep(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	form := fmt.Sprintf(`<form method="post" action="%s">`, treatPath(f))
	for _, c := range []struct {
		step, state, agent string
		paused             bool
		hint               string
	}{
		{"backlog", "idle", "", false, hintRunning},
		{"specification", "idle", "analyste", false, hintRunning},
		{"specification", "validation", "", false, hintRunning},
		{"developpement", "idle", "developpeur", false, hintRunning},
		{"revue", "running", "relecteur", false, hintRunning},
		{"recette", "running", "testeur", false, hintRunning},
		{"recette", "failed", "testeur", false, hintRunning},
		{"recette", "question", "testeur", false, hintRunning},
		{"recette", "cifiles", "testeur", false, hintRunning},
		{"recette", "validation", "testeur", true, hintRunning},
		{"revue", "idle", "relecteur", true, hintRunning},
		{"revue", "idle", "relecteur", false, hintValidation},
		{"recette", "idle", "testeur", false, hintValidation},
		{"recette", "validation", "testeur", false, hintValidation},
	} {
		place(t, s, tk.ID, c.step, c.state, c.agent)
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = c.paused })
		b := blockText(t, h)
		expect(t, b, `<p class="hint">`+c.hint+`</p>`)
		e := item(t, b, f.ID)
		if c.hint == hintValidation {
			inOrder(t, e, append([]string{"Créer un ticket"}, append(confirmation(f), "Écarter")...)...)
			expectNone(t, e, `<button class="quiet">Traiter ici</button>`, " open")
		} else {
			inOrder(t, e, "Créer un ticket", form, `<button class="quiet">Traiter ici</button>`, "Écarter")
			expectNone(t, e, "<details", "confirme")
		}
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = false })

	for _, step := range []string{"integration", "termine"} {
		place(t, s, tk.ID, step, "idle", "")
		b := blockText(t, h)
		expectNone(t, b, "Traiter ici", `class="hint"`)
		expect(t, item(t, b, f.ID), "Créer un ticket", ">Écarter<")
	}
}

func TestEachDefectHasItsConfirmation(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	found := reported(t, s, tk.ID, "revue", "Un", "Deux")
	place(t, s, tk.ID, "recette", "validation", "testeur")
	for _, path := range []string{"/tickets/1", "/tickets/1?de=kanban"} {
		b := html.UnescapeString(foundBlock(t, h, path))
		for _, f := range found {
			e := item(t, b, f.ID)
			inOrder(t, e, confirmation(f)...)
			form := e[strings.Index(e, `<div class="confirm">`):strings.Index(e, "</details>")]
			if got := strings.Contains(form, `name="de" value="kanban"`); got != strings.Contains(path, "kanban") {
				t.Errorf("%s : %s", path, form)
			}
		}
	}
}

func TestTreatHereButtonAbsentOnASettledDefect(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	found := reported(t, s, tk.ID, "revue", "Écarté", "Pris")
	s.SetFindingDismissed(tk.ID, found[0].ID, true)
	ticketFrom(t, s, found[1], "pris")
	other, _ := s.CreateTicket(tk.ProjectID, "bug", "Autre", "d")
	matched(t, s, tk.ID, other.ID, "Rapproché")
	expectNone(t, blockText(t, h), "Traiter ici", `class="hint"`)
}

func TestTreatHereMarksTheDefect(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	found := reported(t, s, tk.ID, "revue", "Un", "Deux")
	place(t, s, tk.ID, "developpement", "running", "developpeur")
	f := found[0]

	rec := do(h, "POST", treatPath(f), map[string][]string{"partie": {"spec"}, "de": {"kanban"}})
	if want := fmt.Sprintf("/tickets/1?partie=spec&de=kanban#defaut-%d", f.ID); rec.Code != 303 || rec.Header().Get("Location") != want {
		t.Fatal(rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if got, _ := s.Ticket(tk.ID); got.State != "running" || got.Agent != "developpeur" {
		t.Fatalf("exécution interrompue : %+v", got)
	}
	b := blockText(t, h)
	expect(t, b, "<span>2 signalés · 1 sans ticket · 1 traité ici</span>", `<section class="found">`)
	e := item(t, b, f.ID)
	expect(t, e, `<span class="badge here">à traiter dans ce ticket</span>Signalé par`,
		"Le ticket ira au Développeur dès que l'exécution en cours sera finie.")
	expectNone(t, e, "Créer un ticket", "Traiter ici", "Écarter", "<button", "<form")
	expect(t, item(t, b, found[1].ID), "Créer un ticket", ">Traiter ici<", ">Écarter<")
}

func TestTreatHereSendsBackAtTheAcceptance(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	place(t, s, tk.ID, "recette", "validation", "testeur")
	if rec := do(h, "POST", treatPath(f), confirmed()); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if got, _ := s.Ticket(tk.ID); got.Step != "developpement" || got.Agent != "developpeur" {
		t.Fatalf("%+v", got)
	}
	expectNone(t, do(h, "GET", "/tickets/1", nil).Body.String(), "Renvoyer au développement")
}

// confirmed is the form of the confirmation of « Traiter ici ».
func confirmed() map[string][]string { return map[string][]string{"confirme": {"1"}} }

func TestTreatHereWithoutConfirmationShowsIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ step, state, agent string }{
		{"recette", "validation", "testeur"},
		{"revue", "idle", "relecteur"},
	} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		found := reported(t, s, tk.ID, "revue", "Un", "Deux")
		f := found[1]
		place(t, s, tk.ID, c.step, c.state, c.agent)
		before, _ := s.Ticket(tk.ID)
		defect, _ := s.Finding(f.ID)

		rec := do(h, "POST", treatPath(f), map[string][]string{"partie": {"revue"}, "de": {"kanban"}})
		if rec.Code != 422 {
			t.Fatal(c.step, rec.Code, rec.Body.String())
		}
		after, _ := s.Ticket(tk.ID)
		if now, _ := s.Finding(f.ID); now != defect || after != before {
			t.Errorf("%s : modifié : %+v %+v", c.step, now, after)
		}
		body := html.UnescapeString(rec.Body.String())
		page := main(t, body)
		if n := strings.Count(page, " open data-unconfirmed>"); n != 1 {
			t.Fatal(c.step, "confirmations ouvertes :", n, page)
		}
		inOrder(t, page, fmt.Sprintf(`<details class="treat" id="defaut-%d-ici" open data-unconfirmed>`, f.ID),
			`<p class="msg warn" role="alert">Le ticket a changé d'état depuis l'affichage de cette fiche. Rien n'a été envoyé : une confirmation est maintenant nécessaire.</p>`,
			"<p>"+confirmText+"</p>", `name="partie" value="revue"`, `name="confirme" value="1"`)
		expect(t, page, `name="de" value="kanban"`)
		expect(t, body, "data-keep", `href="/tickets/1?partie=revue&de=kanban" aria-current="page"`)
		expectNone(t, body, `class="msg error"`)

		// The confirmation of that page: only its defect is decided.
		form := confirmed()
		form["partie"], form["de"] = []string{"revue"}, []string{"kanban"}
		rec = do(h, "POST", treatPath(f), form)
		if want := fmt.Sprintf("/tickets/1?partie=revue&de=kanban#defaut-%d", f.ID); rec.Code != 303 || rec.Header().Get("Location") != want {
			t.Fatal(c.step, rec.Code, rec.Header().Get("Location"))
		}
		if got, _ := s.Ticket(tk.ID); got.Step != "developpement" || got.State != "idle" || got.Agent != "developpeur" {
			t.Errorf("%s : %+v", c.step, got)
		}
		b := blockText(t, h)
		expect(t, item(t, b, f.ID), `<span class="badge here">à traiter dans ce ticket</span>`)
		expect(t, item(t, b, found[0].ID), `<button class="quiet">Traiter ici</button>`)
		expect(t, b, hintRunning)
	}
}

// movedOn refuses for lack of a confirmation, as the engine would have just before the ticket moved again.
type movedOn struct{ *fakeEngine }

func (movedOn) TreatFinding(int64, int64, bool) error { return engine.ErrTreatUnconfirmed }

func TestTreatHereUnconfirmedOnATicketWhichMovedAgain(t *testing.T) {
	t.Parallel()
	_, s, fe, data := app(t)
	h := web.New(web.Deps{Store: s, Engine: movedOn{fe}, DataDir: data})
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	place(t, s, tk.ID, "revue", "running", "relecteur")
	rec := do(h, "POST", treatPath(f), nil)
	body := html.UnescapeString(rec.Body.String())
	if rec.Code != 422 || !strings.Contains(body,
		"Le ticket a changé d'état depuis l'affichage de cette fiche. Rien n'a été envoyé : clique de nouveau sur « Traiter ici ».") {
		t.Fatal(rec.Code, body)
	}
	expectNone(t, body, "data-unconfirmed")
}

func TestTreatedDefectSentences(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	if err := s.TreatFindingHere(tk.ID, f.ID, func(*store.Ticket) error { return nil }); err != nil {
		t.Fatal(err)
	}
	const (
		withSpec = "Le Développeur le corrigera en plus de la spec."
		afterRun = "Le ticket ira au Développeur dès que l'exécution en cours sera finie."
		restart  = "Le Développeur le recevra quand le ticket repartira."
		next     = "Le Développeur le recevra à son prochain passage."
	)
	for _, c := range []struct {
		step, state string
		paused      bool
		want        string
	}{
		{"backlog", "idle", false, withSpec},
		{"specification", "running", false, withSpec},
		{"developpement", "running", false, afterRun},
		{"recette", "running", true, afterRun},
		{"revue", "idle", true, restart},
		{"developpement", "failed", false, restart},
		{"developpement", "question", false, restart},
		{"developpement", "cifiles", false, restart},
		{"developpement", "idle", false, next},
	} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Paused = c.step, c.state, c.paused })
		e := item(t, blockText(t, h), f.ID)
		if !strings.Contains(e, "<p>"+c.want+"</p>") {
			t.Errorf("%+v :\n%s", c, e)
		}
	}

	// Once given to the Developer, for good.
	sub, _ := s.CreateSubscription("a", "tok")
	run, err := s.StartRun(tk.ID, sub.ID, "developpeur", "opus")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkFindingsSent(run.ID, []int64{f.ID}); err != nil {
		t.Fatal(err)
	}
	place(t, s, tk.ID, "termine", "idle", "")
	e := item(t, html.UnescapeString(foundBlock(t, h, "/tickets/1?de=kanban")), f.ID)
	expect(t, e, `<span class="badge here">traité dans ce ticket</span>`,
		`Transmis au <a href="/tickets/1?partie=developpement&de=kanban">Développeur</a>.`)
	expectNone(t, e, "à traiter", "<button")
}

func TestFindingsHeadingWithTreatedDefects(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		here, taken, dismissed, open int
		want                         string
		done                         bool
	}{
		{1, 1, 1, 2, "5 signalés · 2 sans ticket · 1 traité ici · 1 écarté", false},
		{1, 1, 1, 0, "3 signalés · 1 traité ici · 1 écarté", true},
		{2, 0, 0, 0, "2 signalés · 2 traités ici", true},
		{0, 2, 0, 0, "2 signalés · tous ont un ticket", true},
		{0, 0, 2, 0, "2 signalés · rien à traiter · 2 écartés", true},
	} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		n := c.here + c.taken + c.dismissed + c.open
		found := reported(t, s, tk.ID, "revue", []string{"a", "b", "c", "d", "e"}[:n]...)
		for i, f := range found {
			switch {
			case i < c.here:
				s.TreatFindingHere(tk.ID, f.ID, func(*store.Ticket) error { return nil })
			case i < c.here+c.taken:
				ticketFrom(t, s, f, "pris")
			case i < c.here+c.taken+c.dismissed:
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

func TestTreatHereRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		do   func(s *store.Store, tk store.Ticket, f store.Finding)
		want string
	}{
		{"intégration", func(s *store.Store, tk store.Ticket, _ store.Finding) { place(t, s, tk.ID, "integration", "ci", "") },
			"Ce ticket est déjà en intégration : le défaut ne peut plus y être traité. Crée un ticket."},
		{"terminé", func(s *store.Store, tk store.Ticket, _ store.Finding) { place(t, s, tk.ID, "termine", "idle", "") },
			"Ce ticket est terminé : le défaut ne peut plus y être traité. Crée un ticket."},
		{"annulé", func(s *store.Store, tk store.Ticket, _ store.Finding) {
			s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
		}, "Ce ticket est annulé : le défaut ne peut plus y être traité."},
		{"écarté", func(s *store.Store, tk store.Ticket, f store.Finding) { s.SetFindingDismissed(tk.ID, f.ID, true) },
			"Ce défaut a été écarté : rétablis-le pour le traiter ici."},
		{"avec ticket", func(s *store.Store, _ store.Ticket, f store.Finding) { ticketFrom(t, s, f, "pris") },
			"Ce défaut a déjà un ticket : il ne peut pas être traité ici."},
		{"déjà traité", func(s *store.Store, tk store.Ticket, f store.Finding) {
			s.TreatFindingHere(tk.ID, f.ID, func(*store.Ticket) error { return nil })
		}, "Ce défaut est déjà à traiter dans ce ticket."},
	} {
		h, s := treatApp(t)
		tk := sheet(t, s)
		f := reported(t, s, tk.ID, "revue", "Un")[0]
		c.do(s, tk, f)
		before, _ := s.Ticket(tk.ID)
		found, _ := s.Finding(f.ID)
		for _, form := range []map[string][]string{nil, confirmed()} {
			rec := do(h, "POST", treatPath(f), form)
			body := html.UnescapeString(rec.Body.String())
			if rec.Code != 422 || !strings.Contains(body, c.want) {
				t.Error(c.name, rec.Code, body)
			}
			after, _ := s.Ticket(tk.ID)
			if now, _ := s.Finding(f.ID); now != found || after != before {
				t.Errorf("%s : modifié : %+v %+v", c.name, now, after)
			}
			if c.name == "annulé" {
				expectNone(t, body, ">Traiter ici<")
			}
		}
	}
}

func TestTreatHereUnknownDefect(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	other, _ := s.CreateTicket(tk.ProjectID, "bug", "autre", "d")
	for _, path := range []string{
		fmt.Sprintf("/tickets/%d/defauts/%d/ici", other.ID, f.ID),
		"/tickets/1/defauts/999/ici",
		"/tickets/1/defauts/x/ici",
		fmt.Sprintf("/tickets/999/defauts/%d/ici", f.ID),
		fmt.Sprintf("/tickets/x/defauts/%d/ici", f.ID),
	} {
		if rec := do(h, "POST", path, nil); rec.Code != 404 {
			t.Error(path, rec.Code)
		}
	}
	if got, _ := s.Finding(f.ID); got.Here {
		t.Fatal("défaut marqué par un autre ticket")
	}
}

func TestRefusalsOfATreatedDefect(t *testing.T) {
	t.Parallel()
	h, s := treatApp(t)
	tk := sheet(t, s)
	f := reported(t, s, tk.ID, "revue", "Un")[0]
	s.TreatFindingHere(tk.ID, f.ID, func(*store.Ticket) error { return nil })
	rec := do(h, "POST", dismissPath(f), map[string][]string{"on": {"1"}})
	if body := html.UnescapeString(rec.Body.String()); rec.Code != 422 ||
		!strings.Contains(body, "Ce défaut est déjà traité dans ce ticket : il ne peut pas être écarté.") {
		t.Fatal(rec.Code, body)
	}
	rec = do(h, "POST", createPath(f), map[string][]string{"kind": {"bug"}, "title": {"t"}, "description": {"d"}})
	if body := html.UnescapeString(rec.Body.String()); rec.Code != 422 ||
		!strings.Contains(body, "Ce défaut est déjà traité dans ce ticket : aucun ticket n'a été créé.") {
		t.Fatal(rec.Code, body)
	}
}
