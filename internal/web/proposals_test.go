package web_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// proposalApp sert les pages avec le vrai moteur, sans boucle : les décisions changent vraiment la base.
func proposalApp(t *testing.T, sink web.UsageSink) (http.Handler, *store.Store) {
	t.Helper()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	eng := engine.New(engine.Deps{Store: s, DataDir: data})
	clone := func(_ context.Context, _, dir string) (string, error) { return "main", os.MkdirAll(dir, 0o755) }
	isNewton := func(_ context.Context, url string) bool { return strings.Contains(url, "newton") }
	return web.New(web.Deps{Store: s, Engine: eng, DataDir: data, Clone: clone, Usage: sink, IsNewton: isNewton}), s
}

// newtonProject crée le projet Newton et une proposition.
func newtonProject(t *testing.T, s *store.Store) (store.Project, store.Ticket) {
	t.Helper()
	p, err := s.CreateProject("newton", "git@github.com:moi/newton.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	s.SetNewton(p.ID, true)
	tk, err := s.CreateProposal(p.ID, "feature", "Résumer les mesures", "Un **résumé** hebdomadaire.", store.Origin{Audit: "7", Pass: "Usage"})
	if err != nil {
		t.Fatal(err)
	}
	return p, tk
}

// page rend le contenu d'une page, sans la barre du haut.
func proposalPage(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	rec := do(h, "GET", path, nil)
	if rec.Code != 200 {
		t.Fatal(path, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

const originLine = "Origine : <b>audit 7</b> · passe <b>Usage</b>"

func want(t *testing.T, body string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(body, p) {
			t.Errorf("absent : %q", p)
		}
	}
}

func reject(t *testing.T, body string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(body, p) {
			t.Errorf("présent à tort : %q", p)
		}
	}
}

func TestProposalInInbox(t *testing.T) {
	t.Parallel()
	h, s := proposalApp(t, nil)
	p, prop := newtonProject(t, s)
	if rec := do(h, "GET", "/", nil); rec.Header().Get("Location") != "/a-traiter" {
		t.Fatal("accueil :", rec.Header().Get("Location"))
	}
	body := proposalPage(t, h, "/a-traiter")
	want(t, body, "À traiter · 1", "Proposition · newton", "<strong>résumé</strong>", originLine,
		fmt.Sprintf(`action="/tickets/%d/valider-proposition"`, prop.ID), fmt.Sprintf(`action="/tickets/%d/rejeter-proposition"`, prop.ID),
		`name="retour" value="/a-traiter"`)

	// Un ticket arrêté au Backlog, créé après, passe devant.
	stopped, _ := s.CreateTicket(p.ID, "bug", "Arrêté au Backlog", "d")
	s.UpdateTicket(stopped.ID, func(x *store.Ticket) { x.State = "failed" })
	body = proposalPage(t, h, "/a-traiter")
	want(t, body, "À traiter · 2")
	if a, b := strings.Index(body, "Arrêté · newton"), strings.Index(body, "Proposition · newton"); a < 0 || b < a {
		t.Fatal("ordre :", a, b)
	}
	// La vue d'ensemble répond et ne compte pas la proposition au Backlog.
	over := proposalPage(t, h, "/projets")
	if n := regexp.MustCompile(`<td class="n[^"]*">1</td>`).FindAllString(over, -1); len(n) != 1 {
		t.Fatal("colonnes de la vue d'ensemble :", n)
	}
}

func TestProposalSheet(t *testing.T) {
	t.Parallel()
	h, s := proposalApp(t, nil)
	_, prop := newtonProject(t, s)
	path := fmt.Sprintf("/tickets/%d", prop.ID)
	body := proposalPage(t, h, path)
	want(t, body, originLine, "À valider ou rejeter", "Propositions", "<strong>résumé</strong>",
		"Valider et envoyer au Backlog", "Confirmer le rejet", "Passer en premier", `maxlength="10000"`)
	reject(t, body, "Mettre en pause", "Annuler le ticket", "attend son tour au Backlog", `class="tabs"`)

	// Pause et annulation envoyées quand même : refusées, la proposition ne change pas.
	before, _ := s.Ticket(prop.ID)
	for _, c := range []struct {
		path string
		form url.Values
	}{{path + "/pause", url.Values{"on": {"1"}}}, {path + "/annuler", nil}} {
		rec := do(h, "POST", c.path, c.form)
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), "se valide ou se rejette") {
			t.Fatal(c.path, rec.Code)
		}
	}
	do(h, "POST", path+"/valider", nil) // la route des points d'arrêt ne valide pas une proposition
	if after, _ := s.Ticket(prop.ID); after != before {
		t.Fatalf("%+v -> %+v", before, after)
	}

	// Validée : l'origine reste à toutes les étapes.
	if rec := do(h, "POST", path+"/valider-proposition", nil); rec.Code != 303 || rec.Header().Get("Location") != path {
		t.Fatal(rec.Code, rec.Header().Get("Location"))
	}
	body = proposalPage(t, h, path)
	want(t, body, originLine, "attend son tour au Backlog", "Mettre en pause", "Annuler le ticket")
	reject(t, body, "valider-proposition")
	for _, step := range []string{"specification", "developpement", "revue", "recette", "integration", "termine"} {
		s.UpdateTicket(prop.ID, func(x *store.Ticket) { x.Step = step })
		want(t, proposalPage(t, h, path), originLine)
	}
	if rec := do(h, "POST", path+"/valider-proposition", nil); rec.Code != 422 {
		t.Fatal("seconde validation :", rec.Code)
	}
	if rec := do(h, "POST", path+"/rejeter-proposition", url.Values{"reason": {"non"}}); rec.Code != 422 {
		t.Fatal("rejet d'un ticket validé :", rec.Code)
	}

	// Un ticket créé à la main n'affiche aucune origine.
	plain, _ := s.CreateTicket(prop.ProjectID, "bug", "t", "d")
	reject(t, proposalPage(t, h, fmt.Sprintf("/tickets/%d", plain.ID)), "Origine :")
}

func TestRejectProposalFromPages(t *testing.T) {
	t.Parallel()
	h, s := proposalApp(t, nil)
	p, prop := newtonProject(t, s)
	path := fmt.Sprintf("/tickets/%d/rejeter-proposition", prop.ID)
	for reason, msg := range map[string]string{
		"":                         "Le motif est obligatoire.",
		"  \n\t ":                  "Le motif est obligatoire.",
		strings.Repeat("é", 10001): "Le motif dépasse 10 000 caractères.",
	} {
		rec := do(h, "POST", path, url.Values{"reason": {reason}})
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), msg) {
			t.Fatal(msg, rec.Code)
		}
		if got, _ := s.Ticket(prop.ID); got.Archived {
			t.Fatal("rejetée malgré le refus")
		}
	}
	long := strings.Repeat("é", 10000)
	rec := do(h, "POST", path, url.Values{"reason": {long}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/" {
		t.Fatal(rec.Code, rec.Header().Get("Location"))
	}
	if list, _ := s.Rejections(p.ID); len(list) != 1 || list[0].Reason != long {
		t.Fatal("motif non enregistré")
	}
	reject(t, proposalPage(t, h, "/a-traiter"), "Proposition · newton")
	if rec := do(h, "GET", fmt.Sprintf("/tickets/%d", prop.ID), nil); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestDecisionsReturnToInbox(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s := proposalApp(t, sink)
	p, first := newtonProject(t, s)
	second, _ := s.CreateProposal(p.ID, "bug", "seconde", "d", store.Origin{Audit: "7", Pass: "Code"})
	back := url.Values{"retour": {"/a-traiter"}}
	for _, c := range []struct {
		action string
		id     int64
		path   string
		form   url.Values
	}{
		{store.ActValiderProposition, first.ID, "valider-proposition", back},
		{store.ActRejeterProposition, second.ID, "rejeter-proposition", url.Values{"retour": {"/a-traiter"}, "reason": {"non"}}},
	} {
		rec := doAs(h, "POST", fmt.Sprintf("/tickets/%d/%s", c.id, c.path), c.form, nav)
		if rec.Code != 303 || rec.Header().Get("Location") != "/a-traiter" {
			t.Fatal(c.action, rec.Code, rec.Header().Get("Location"))
		}
		rows := sink.all()
		if got := rows[len(rows)-1]; got.Action != c.action || got.TicketID != c.id || got.Result != store.UsageAcceptee {
			t.Fatalf("%+v", got)
		}
		reject(t, proposalPage(t, h, "/a-traiter"), fmt.Sprintf(`href="/a-traiter?ticket=%d"`, c.id))
	}
	if n := len(sink.all()); n != 2 {
		t.Fatal("lignes d'usage :", n)
	}
}

func TestProposalColumnOnNewtonOnly(t *testing.T) {
	t.Parallel()
	h, s := proposalApp(t, nil)
	// L'ajout d'un projet reconnu le marque ; l'instance réelle ne crée jamais d'exemple.
	for _, name := range []string{"newton", "autre"} {
		if rec := do(h, "POST", "/projets", url.Values{"name": {name}, "remote_url": {"git@github.com:moi/" + name + ".git"}}); rec.Code != 303 {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
	for _, id := range []int64{1, 2} {
		if list, _ := s.TicketsByProject(id); len(list) != 0 {
			t.Fatalf("ticket créé à l'ajout : %+v", list)
		}
	}
	body := proposalPage(t, h, "/projets/1")
	if a, b := strings.Index(body, `data-step="propositions"`), strings.Index(body, `data-step="backlog"`); a < 0 || b < a {
		t.Fatal("colonne :", a, b)
	}
	reject(t, proposalPage(t, h, "/projets/2"), "propositions")

	prop, _ := s.CreateProposal(1, "bug", "Lignes coupées", "d", store.Origin{Audit: "7", Pass: "Code"})
	body = proposalPage(t, h, "/projets/1")
	want(t, body, `<span>Propositions</span> <span class="count">1</span>`, `class="card proposition"`, "Lignes coupées",
		`<span class="kind bug">bug</span>`, "À valider ou rejeter",
		fmt.Sprintf(`action="/tickets/%d/valider-proposition"`, prop.ID), fmt.Sprintf(`action="/tickets/%d/rejeter-proposition"`, prop.ID),
		fmt.Sprintf(`<details id="rejeter-%d">`, prop.ID), `name="retour" value="/projets/1"`)

	// « Nouveau ticket » crée toujours au Backlog.
	do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"à la main"}, "description": {"d"}})
	list, _ := s.TicketsByProject(1)
	if len(list) != 2 || list[1].Step != "backlog" {
		t.Fatalf("%+v", list)
	}

	back := url.Values{"retour": {"/projets/1"}}
	rec := do(h, "POST", fmt.Sprintf("/tickets/%d/valider-proposition", prop.ID), back)
	if rec.Code != 303 || rec.Header().Get("Location") != "/projets/1" {
		t.Fatal(rec.Code, rec.Header().Get("Location"))
	}
	other, _ := s.CreateProposal(1, "bug", "autre idée", "d", store.Origin{})
	back.Set("reason", "non")
	rec = do(h, "POST", fmt.Sprintf("/tickets/%d/rejeter-proposition", other.ID), back)
	if rec.Code != 303 || rec.Header().Get("Location") != "/projets/1" {
		t.Fatal(rec.Code, rec.Header().Get("Location"))
	}
	reject(t, proposalPage(t, h, "/projets/1"), "autre idée", `class="card proposition"`)
}
