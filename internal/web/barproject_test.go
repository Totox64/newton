package web_test

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"newton/internal/store"
)

var (
	navRe       = regexp.MustCompile(`(?s)<nav aria-label="Navigation principale">.*?</nav>`)
	barLinkRe   = regexp.MustCompile(`(?s)<a class="tab project( on)?" href="([^"]*)" title="([^"]*)"><svg aria-hidden="true"[^>]*>.*?</svg><span>([^<]*)</span></a>`)
	activeTabRe = regexp.MustCompile(`<a class="tab[^"]* on" href="([^"]*)"`)
)

// barLink est le lien de projet de la barre.
type barLink struct {
	on                bool
	href, title, name string
}

func barOf(t *testing.T, h http.Handler, path string, hdr map[string]string) (link *barLink, active []string) {
	t.Helper()
	rec := doAs(h, "GET", path, nil, hdr)
	if rec.Code != 200 {
		t.Fatal(path, rec.Code)
	}
	nav := navRe.FindString(rec.Body.String())
	if nav == "" {
		t.Fatal(path, "barre absente")
	}
	if m := barLinkRe.FindStringSubmatch(nav); m != nil {
		link = &barLink{on: m[1] != "", href: m[2], title: m[3], name: m[4]}
	} else if strings.Contains(nav, "tab project") {
		t.Fatal(path, "lien de projet mal formé", nav)
	}
	for _, m := range activeTabRe.FindAllStringSubmatch(nav, -1) {
		href := m[1]
		if strings.Contains(m[0], "tab project") {
			href = "projet"
		}
		active = append(active, href)
	}
	return link, active
}

func projectPath(p store.Project) string { return fmt.Sprintf("/projets/%d", p.ID) }

// Le lien est sur tous les écrans ; il est le seul onglet actif sur le kanban, la fiche et le journal.
func TestProjectLinkOnEveryScreen(t *testing.T) {
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	ticket := fmt.Sprintf("/tickets/%d", tk.ID)
	for path, want := range map[string]string{
		"/a-traiter":         "/a-traiter",
		"/projets":           "/projets",
		"/mesures":           "/mesures",
		"/mesures/technique": "/mesures",
		"/mesures/usage":     "/mesures",
		"/reglages":          "",
		projectPath(p):       "projet",
		ticket:               "projet",
		ticket + "/journal":  "projet",
	} {
		link, active := barOf(t, h, path, nil)
		if link == nil {
			t.Fatal(path, "lien absent")
		}
		if link.name != "boutique" || link.title != "boutique" || link.href != projectPath(p) {
			t.Fatal(path, *link)
		}
		if link.on != (want == "projet") {
			t.Fatal(path, "actif =", link.on)
		}
		if got := strings.Join(active, ","); got != want {
			t.Fatalf("%s : onglets actifs %q, attendu %q", path, got, want)
		}
	}
}

// Sans consultation, aucun lien avec zéro ou plusieurs projets ; le nom est échappé.
func TestProjectLinkAbsentAndEscaped(t *testing.T) {
	h, s, _, _ := app(t)
	if link, _ := barOf(t, h, "/reglages", nil); link != nil {
		t.Fatal(*link)
	}
	p, _ := s.CreateProject("<b>gras</b>", "u", "main")
	link, _ := barOf(t, h, "/reglages", nil)
	if link == nil || link.name != "&lt;b&gt;gras&lt;/b&gt;" || link.title != link.name || link.href != projectPath(p) {
		t.Fatal(link)
	}
	s.CreateProject("autre", "u", "main")
	if link, _ := barOf(t, h, "/reglages", nil); link != nil {
		t.Fatal(*link)
	}
}
