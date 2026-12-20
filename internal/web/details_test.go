package web_test

import (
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
	h, s, _, _ := app(t)
	_, spec, recette, _ := four(t, s)
	no := false
	s.UpdateTicket(spec.ID, func(x *store.Ticket) { x.Autonomous = &no })
	pages := []string{"/a-traiter?ticket=" + itoa(spec.ID), "/a-traiter?ticket=" + itoa(recette.ID), "/projets", "/projets/1",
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
