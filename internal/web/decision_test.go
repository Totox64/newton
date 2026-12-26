package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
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
		"creer":                 "Ticket créé",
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
		"?fait=repondre&ticket=2", "?fait=repondre&ticket=3", "?fait=repondre&ticket=99", "?fait=repondre&ticket=x",
		"?fait=creer&ticket=2", "?fait=creer&ticket=3", "?fait=creer&ticket=99"} {
		if b := seen(t, h, "/projets/1"+query); strings.Contains(b, "toast") {
			t.Error(query, "montre une confirmation")
		}
	}
}

func TestRefusedTextIsKept(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	_, tk := decidable(t, s, "specification", "validation")
	sub, _ := s.CreateSubscription("essai", "jeton")
	run, err := s.StartRun(tk.ID, sub.ID, "developpeur", "sonnet")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AskQuestion(tk.ID, run.ID, "Laquelle ?"); err != nil {
		t.Fatal(err)
	}

	const typed = "Ligne une <script>\nLigne deux & \"trois\""
	const escaped = "Ligne une &lt;script&gt;\nLigne deux &amp; &#34;trois&#34;"
	cases := []struct {
		path, field, unsent string
		part                string
		shown               [][2]string // steps and states that show the form
		details             string      // fold that must be open, "" for a form that is not folded
		hidden              [2]string   // step and state that do not show it
	}{
		{"repondre", "answer", "Répondre", "", [][2]string{{"developpement", "question"}}, "", [2]string{"developpement", "running"}},
		{"modifier", "comment", "Demander une modification · partie Architecture", "architecture",
			[][2]string{{"specification", "validation"}}, "modifier-1", [2]string{"developpement", "running"}},
		{"renvoyer", "comment", "Renvoyer au développement", "", [][2]string{{"recette", "validation"}}, "renvoyer-1", [2]string{"revue", "running"}},
		{"renvoyer", "comment", "Renvoyer au développement", "", [][2]string{{"integration", "cifiles"}}, "refuser-ci-1", [2]string{"revue", "running"}},
		{"renvoyer", "comment", "Renvoyer au développement", "", [][2]string{{"integration", "nocommit"}}, "renvoyer-1", [2]string{"revue", "failed"}},
		{"rejeter-proposition", "reason", "Rejeter la proposition", "", [][2]string{{"propositions", "idle"}}, "rejeter-1", [2]string{"backlog", "idle"}},
	}
	put := func(step, state string) {
		t.Helper()
		if _, err := s.UpdateTicket(tk.ID, func(x *store.Ticket) {
			x.Step, x.State, x.Error = step, state, ""
			if state == "nocommit" {
				x.State, x.Error = "failed", workflow.NoCommitPrefix
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range cases {
		for _, de := range []string{"", "kanban"} {
			form := url.Values{c.field: {typed}}
			if c.part != "" {
				form.Set("part", c.part)
			}
			if de != "" {
				form.Set("de", de)
			}
			refused := func() string {
				t.Helper()
				fe.next = workflow.ErrNotWaiting
				defer func() { fe.next = nil }()
				rec := do(h, "POST", "/tickets/1/"+c.path, form)
				if rec.Code != 422 || strings.Contains(rec.Body.String(), "toast") {
					t.Fatal(c.path, rec.Code)
				}
				return rec.Body.String()
			}
			name := fmt.Sprintf("%s %s de=%q", c.path, c.shown[0], de)

			put(c.shown[0][0], c.shown[0][1])
			b := refused()
			if !strings.Contains(b, `name="`+c.field+`" rows="3" required maxlength="10000">`+"\n"+escaped+"</textarea>") {
				t.Error(name, "champ non rempli", b)
			}
			if c.details != "" && !strings.Contains(b, `<details id="`+c.details+`" open>`) {
				t.Error(name, "formulaire replié")
			}
			if c.part != "" && !strings.Contains(b, `<option value="`+c.part+`" selected>`) {
				t.Error(name, "partie non choisie")
			}
			if strings.Contains(b, "Ton texte") {
				t.Error(name, "texte répété hors du formulaire")
			}
			if got := strings.Contains(b, `name="de" value="kanban"`); got != (de == "kanban") {
				t.Error(name, "origine", got)
			}

			put(c.hidden[0], c.hidden[1])
			b = refused()
			want := `<h2>Ton texte n'a pas été envoyé</h2>`
			block := `<p class="muted">` + c.unsent + `. Copie-le si tu veux le réutiliser.</p>`
			if !strings.Contains(b, want) || !strings.Contains(b, block) || !strings.Contains(b, `<p class="unsent">`+escaped+`</p>`) {
				t.Error(name, "texte perdu", b)
			}
			if strings.Index(b, want) > strings.Index(b, `class="head"`) || strings.Index(b, want) < strings.Index(b, `class="msg error"`) {
				t.Error(name, "le texte doit suivre l'erreur")
			}
		}
	}

	// A text refused by Newton itself, too long or blank, is kept as typed.
	put("specification", "validation")
	for text, message := range map[string]string{strings.Repeat("x", 10_001): "dépasse", "  \n ": "est vide"} {
		rec := do(h, "POST", "/tickets/1/modifier", url.Values{"part": {"spec"}, "comment": {text}, "de": {"kanban"}})
		b := rec.Body.String()
		if rec.Code != 422 || !strings.Contains(b, message) || !strings.Contains(b, `maxlength="10000">`+"\n"+text+"</textarea>") {
			t.Error(message, rec.Code)
		}
	}
	// The same decision, sent again and accepted, goes back to the board.
	rec := do(h, "POST", "/tickets/1/modifier", url.Values{"part": {"spec"}, "comment": {"c"}, "de": {"kanban"}})
	if to := rec.Header().Get("Location"); to != "/projets/1?fait=modifier-spec&ticket=1" {
		t.Error(to)
	}
	// A sheet that was not refused is empty and folded.
	if b := seen(t, h, "/tickets/1"); strings.Contains(b, `open>`+"\n    <summary>Demander") || !strings.Contains(b, `maxlength="10000"></textarea>`) {
		t.Error(b)
	}
}
