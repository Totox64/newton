package web_test

import (
	"net/http"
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
