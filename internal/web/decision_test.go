package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"newton/internal/store"
)

// decidable creates a project and a ticket in the given step and state, with the sections a sheet reads.
func decidable(t *testing.T, s *store.Store, step, state string) (store.Project, store.Ticket) {
	t.Helper()
	p, err := s.CreateProject("p", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	tk, err := s.CreateTicket(p.ID, "feature", "Titre <b>", "d")
	if err != nil {
		t.Fatal(err)
	}
	tk, err = s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State = step, state })
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"spec", "design", "architecture"} {
		if err := s.PutSection(tk.ID, part, "texte"); err != nil {
			t.Fatal(err)
		}
	}
	return p, tk
}

func seen(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	rec := do(h, "GET", path, nil)
	if rec.Code != 200 {
		t.Fatal(path, rec.Code)
	}
	return rec.Body.String()
}

var postForms = regexp.MustCompile(`(?s)<form[^>]*action="/tickets/1/[^"]*".*?</form>`)

func TestSheetKeepsBoardOrigin(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	decidable(t, s, "specification", "validation")
	if b := seen(t, h, "/projets/1"); !strings.Contains(b, `href="/tickets/1?de=kanban"`) {
		t.Fatal("la carte ne porte pas l'origine", b)
	}

	b := seen(t, h, "/tickets/1?de=kanban")
	for _, want := range []string{`href="/tickets/1?partie=design&amp;de=kanban"`, `data-path="/tickets/1?partie=spec&amp;de=kanban"`} {
		if !strings.Contains(b, want) {
			t.Error("absent :", want)
		}
	}
	forms := postForms.FindAllString(b, -1)
	// PRIO, Autonome, Passer en premier, pause, annuler, valider, modifier.
	if len(forms) != 7 {
		t.Fatal(len(forms), forms)
	}
	for _, f := range forms {
		if !strings.Contains(f, `name="de" value="kanban"`) {
			t.Error("formulaire sans origine", f)
		}
	}

	for _, path := range []string{"/tickets/1", "/tickets/1?de=ailleurs", "/tickets/1?partie=design", "/a-traiter?ticket=1", "/tickets/1/journal"} {
		if b := seen(t, h, path); strings.Contains(b, "de=kanban") || strings.Contains(b, `name="de"`) || strings.Contains(b, "de=ailleurs") {
			t.Error(path, "porte une origine", b)
		}
	}
}

func TestProposalCardKeepsBoardOrigin(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.SetNewton(p.ID, true)
	if _, err := s.CreateProposal(p.ID, "feature", "t", "d", store.Origin{Audit: "1", Pass: "usage"}); err != nil {
		t.Fatal(err)
	}
	if b := seen(t, h, "/projets/1"); !strings.Contains(b, `<a class="t" href="/tickets/1?de=kanban"`) {
		t.Fatal(b)
	}
}

func TestAcceptedActionDestination(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	_, tk := decidable(t, s, "specification", "validation")
	cases := []struct {
		step, path string
		form       url.Values
		plain      string // destination of a sheet opened otherwise
		board      string // destination of a sheet opened from the board
	}{
		{"specification", "valider", nil, "/tickets/1", "/projets/1?fait=valider-spec&ticket=1"},
		{"recette", "valider", nil, "/tickets/1", "/projets/1?fait=valider-recette&ticket=1"},
		{"developpement", "repondre", url.Values{"answer": {"oui"}}, "/tickets/1", "/projets/1?fait=repondre&ticket=1"},
		{"revue", "relancer", nil, "/tickets/1", "/projets/1?fait=relancer&ticket=1"},
		{"specification", "modifier", url.Values{"part": {"spec"}, "comment": {"c"}}, "/tickets/1", "/projets/1?fait=modifier-spec&ticket=1"},
		{"specification", "modifier", url.Values{"part": {"design"}, "comment": {"c"}}, "/tickets/1", "/projets/1?fait=modifier-design&ticket=1"},
		{"specification", "modifier", url.Values{"part": {"architecture"}, "comment": {"c"}}, "/tickets/1", "/projets/1?fait=modifier-architecture&ticket=1"},
		{"recette", "renvoyer", url.Values{"comment": {"c"}}, "/tickets/1", "/projets/1?fait=renvoyer&ticket=1"},
		{"integration", "autoriser-ci", nil, "/tickets/1", "/projets/1?fait=autoriser-ci&ticket=1"},
		{"propositions", "valider-proposition", nil, "/tickets/1", "/projets/1?fait=valider-proposition&ticket=1"},
		{"revue", "pause", url.Values{"on": {"1"}}, "/tickets/1", "/tickets/1?de=kanban"},
		{"revue", "pause", url.Values{"on": {"0"}}, "/tickets/1", "/tickets/1?de=kanban"},
		{"revue", "autonome", url.Values{"mode": {"oui"}}, "/tickets/1", "/tickets/1?de=kanban"},
		{"revue", "autonome", url.Values{"mode": {"non"}}, "/tickets/1", "/tickets/1?de=kanban"},
		{"revue", "autonome", url.Values{"mode": {"projet"}}, "/tickets/1", "/tickets/1?de=kanban"},
		{"revue", "premier", nil, "/tickets/1", "/tickets/1?de=kanban"},
		{"revue", "prio", url.Values{"on": {"1"}}, "/tickets/1", "/tickets/1?de=kanban"},
		{"propositions", "rejeter-proposition", url.Values{"reason": {"r"}}, "/", "/"},
		{"revue", "annuler", nil, "/", "/"},
	}
	for _, c := range cases {
		if _, err := s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = c.step }); err != nil {
			t.Fatal(err)
		}
		for _, origin := range []struct {
			de, retour, to string
		}{{"", "", c.plain}, {"kanban", "", c.board}, {"ailleurs", "", c.plain}, {"", "/a-traiter", "/a-traiter"}, {"kanban", "/a-traiter", "/a-traiter"}} {
			form := url.Values{}
			for k, v := range c.form {
				form[k] = v
			}
			if origin.de != "" {
				form.Set("de", origin.de)
			}
			if origin.retour != "" {
				form.Set("retour", origin.retour)
			}
			fe.reset()
			rec := do(h, "POST", "/tickets/1/"+c.path, form)
			if rec.Code != 303 || rec.Header().Get("Location") != origin.to || len(fe.got()) != 1 {
				t.Errorf("%s %s %v: %d vers %q, attendu %q (%q)", c.step, c.path, form, rec.Code, rec.Header().Get("Location"), origin.to, fe.got())
			}
		}
	}
}

func TestBoardConfirmation(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := decidable(t, s, "developpement", "running")
	labels := map[string]string{
		"valider-spec":          "Spécification validée",
		"valider-recette":       "Recette validée",
		"repondre":              "Réponse envoyée",
		"relancer":              "Ticket relancé",
		"modifier-spec":         "Modification demandée : Spec",
		"modifier-design":       "Modification demandée : Design",
		"modifier-architecture": "Modification demandée : Architecture",
		"renvoyer":              "Renvoyé au développement",
		"autoriser-ci":          "Changements de CI autorisés",
		"valider-proposition":   "Proposition validée, envoyée au Backlog",
	}
	for key, label := range labels {
		b := seen(t, h, "/projets/1?fait="+key+"&ticket=1")
		_, after, _ := strings.Cut(b, "</main>")
		want := `<div class="toast" role="status"><div><b><span aria-hidden="true">✓</span> ` + label + `</b>#1 · Titre &lt;b&gt;</div><a href="/tickets/1">Voir la fiche</a></div>`
		if !strings.Contains(after, want) {
			t.Error(key, after)
		}
		if !strings.Contains(b, `data-path="/projets/1"`) {
			t.Error(key, "adresse relue")
		}
	}

	other, _ := s.CreateProject("autre", "u", "main")
	s.CreateTicket(other.ID, "feature", "ailleurs", "d")
	gone, _ := s.CreateTicket(p.ID, "feature", "annulé", "d")
	s.UpdateTicket(gone.ID, func(x *store.Ticket) { x.Archived = true })
	for _, query := range []string{"", "?fait=repondre", "?ticket=1", "?fait=inconnu&ticket=1", "?fait=modifier-revue&ticket=1",
		"?fait=repondre&ticket=2", "?fait=repondre&ticket=3", "?fait=repondre&ticket=99", "?fait=repondre&ticket=x"} {
		if b := seen(t, h, "/projets/1"+query); strings.Contains(b, "toast") {
			t.Error(query, "montre une confirmation")
		}
	}
}
