package web_test

import (
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"newton/internal/store"
)

var detailsTag = regexp.MustCompile(`<details\b[^>]*>`)
var idAttr = regexp.MustCompile(`\bid="([^"]+)"`)

// Review Focus 2 : la mise à jour en direct garde dépliés les blocs que l'utilisateur a ouverts.
// Elle les retrouve par leur identifiant : chacun doit en avoir un, unique dans sa page.
func TestDetailsHaveStableIds(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	_, spec, recette, _ := four(t, s)
	no := false
	s.UpdateTicket(spec.ID, func(x *store.Ticket) { x.Autonomous = &no })
	ci := waiting(t, s, 1, "CI touchée", "revue", "cifiles", "relecteur")
	pages := []string{"/a-traiter?ticket=" + itoa(ci.ID), "/tickets/" + itoa(ci.ID), "/a-traiter?ticket=" + itoa(spec.ID), "/a-traiter?ticket=" + itoa(recette.ID), "/projets", "/projets/1",
		"/tickets/" + itoa(spec.ID), "/tickets/" + itoa(recette.ID), "/tickets/" + itoa(spec.ID) + "/journal", "/reglages"}
	found := 0
	for _, path := range pages {
		rec := do(h, "GET", path, nil)
		if rec.Code != 200 {
			t.Fatalf("%s : %d", path, rec.Code)
		}
		seen := map[string]bool{}
		for _, tag := range detailsTag.FindAllString(rec.Body.String(), -1) {
			found++
			m := idAttr.FindStringSubmatch(tag)
			if m == nil {
				t.Errorf("%s : bloc dépliable sans identifiant : %s", path, tag)
				continue
			}
			if seen[m[1]] {
				t.Errorf("%s : identifiant %q en double", path, m[1])
			}
			seen[m[1]] = true
		}
	}
	if found < 8 {
		t.Fatal("blocs dépliables trouvés :", found)
	}
}

// La page porte la version de la base au moment de son rendu : le script part de là, sans rien manquer.
func TestPageCarriesVersion(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	version := func() string {
		m := regexp.MustCompile(`<body data-version="(\d+)"`).FindStringSubmatch(do(h, "GET", "/projets", nil).Body.String())
		if m == nil {
			t.Fatal("version absente de la page")
		}
		return m[1]
	}
	a := version()
	s.CreateProject("p", "u", "main")
	if b := version(); b == a {
		t.Fatal("la version de la page ne suit pas la base")
	}
	if js := do(h, "GET", "/static/newton.js", nil).Body.String(); !strings.Contains(js, "/version") || strings.Contains(js, "/etat") {
		t.Fatal("le script doit suivre /version et plus /etat")
	}
}

var bodyPath = regexp.MustCompile(`<body[^>]*\sdata-path="([^"]*)"`)

// refreshPath rend l'adresse que le script relit pour mettre la page à jour.
func refreshPath(t *testing.T, body string) string {
	t.Helper()
	m := bodyPath.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("adresse de mise à jour absente de la page")
	}
	return html.UnescapeString(m[1])
}

// Chaque page dit quelle adresse relire pour se mettre à jour : après un formulaire refusé,
// l'adresse du navigateur est celle d'une action, qui ne se relit pas.
func TestPagesSayWhatToRefresh(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	_, spec, _, _ := four(t, s)
	id := itoa(spec.ID)
	for path, want := range map[string]string{
		"/projets":       "/projets",
		"/projets/1":     "/projets/1",
		"/reglages":      "/reglages",
		"/tickets/" + id: "/tickets/" + id + "?partie=spec",
		"/tickets/" + id + "?partie=architecture": "/tickets/" + id + "?partie=architecture",
		"/tickets/" + id + "/journal":             "/tickets/" + id + "/journal",
	} {
		if got := refreshPath(t, do(h, "GET", path, nil).Body.String()); got != want {
			t.Errorf("%s : adresse de mise à jour %q, attendu %q", path, got, want)
		}
	}
	// Formulaires refusés : la page garde son message et ce qui était saisi (data-keep), et dit où lire la suite.
	for _, c := range []struct {
		path, want string
		form       url.Values
	}{
		{"/projets", "/projets", url.Values{"name": {"x"}, "remote_url": {"mauvais"}}},
		{"/projets/1/tickets", "/projets/1", url.Values{"kind": {"bug"}, "title": {" "}}},
		{"/tickets/" + id + "/modifier", "/tickets/" + id + "?partie=spec", url.Values{"part": {"spec"}, "comment": {" "}}},
		{"/reglages/abonnements", "/reglages", url.Values{"name": {""}, "token": {""}}},
	} {
		rec := do(h, "POST", c.path, c.form)
		body := rec.Body.String()
		if rec.Code != 422 || refreshPath(t, body) != c.want || !strings.Contains(body, "<main data-keep") {
			t.Errorf("%s : %d, adresse %q, gardée : %t", c.path, rec.Code, refreshPath(t, body), strings.Contains(body, "<main data-keep"))
		}
	}
	// Une page ordinaire se laisse remplacer.
	if body := do(h, "GET", "/projets", nil).Body.String(); strings.Contains(body, "data-keep") {
		t.Fatal("page ordinaire marquée à garder")
	}
	// Le résultat d'un essai d'abonnement reste affiché lui aussi.
	if body := do(h, "POST", "/reglages/abonnements/1/tester", nil).Body.String(); !strings.Contains(body, "<main data-keep") || refreshPath(t, body) != "/reglages" {
		t.Fatal("résultat de l'essai d'abonnement non gardé")
	}
}

// Seconde ligne de défense : même si un contenu hostile passait le rendu, la page refuse tout script
// qui ne vient pas de Newton, et tout envoi de formulaire vers l'extérieur.
func TestContentSecurityPolicy(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateTicket(p.ID, "feature", "t", "d")
	for _, path := range []string{"/projets", "/a-traiter", "/tickets/1", "/reglages"} {
		csp := do(h, "GET", path, nil).Header().Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "script-src 'self';", "form-action 'self'", "base-uri 'none'", "frame-ancestors 'none'", "object-src 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s : %q absent de %q", path, want, csp)
			}
		}
	}
	// Une pièce garde son bac à sable.
	os.MkdirAll(fe.PiecesDir(1), 0o755)
	os.WriteFile(filepath.Join(fe.PiecesDir(1), "m.html"), []byte("x"), 0o644)
	if csp := do(h, "GET", "/tickets/1/pieces/m.html", nil).Header().Get("Content-Security-Policy"); csp != "sandbox allow-scripts" {
		t.Fatal(csp)
	}
}
