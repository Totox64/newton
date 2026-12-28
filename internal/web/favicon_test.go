package web_test

import (
	"context"
	"encoding/xml"
	"net/url"
	"os"
	"strings"
	"testing"

	"newton/internal/web"
)

// The tab icon is only shown when it is served with an image type and is well-formed SVG.
func TestFaviconServed(t *testing.T) {
	t.Parallel()
	h, _, _, _ := app(t)
	rec := do(h, "GET", "/static/favicon.svg", nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/svg+xml") {
		t.Fatal("type :", ct)
	}
	var root struct{ XMLName xml.Name }
	if err := xml.Unmarshal(rec.Body.Bytes(), &root); err != nil {
		t.Fatal(err)
	}
	if root.XMLName.Local != "svg" {
		t.Fatal("racine :", root.XMLName.Local)
	}
}

// Every screen declares the icon once, in its head, with an address that changes with the build.
func TestFaviconOnEveryScreen(t *testing.T) {
	t.Parallel()
	_, s, fe, data := app(t)
	h := web.New(web.Deps{Store: s, Engine: fe, DataDir: data, Version: "abc1234",
		Clone: func(_ context.Context, _, dir string) (string, error) { return "main", os.MkdirAll(dir, 0o755) }})
	if rec := do(h, "POST", "/projets", url.Values{"name": {"boutique"}, "remote_url": {"git@github.com:x/boutique.git"}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"desc"}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	const icon = `<link rel="icon" type="image/svg+xml" href="/static/favicon.svg?v=abc1234">`
	for _, path := range []string{"/a-traiter", "/projets", "/projets/1", "/projets/1/termines", "/tickets/1", "/tickets/1/journal",
		"/mesures", "/mesures/technique", "/mesures/usage", "/mesures/poids", "/reglages"} {
		rec := do(h, "GET", path, nil)
		if rec.Code != 200 {
			t.Error(path, rec.Code)
			continue
		}
		head, _, found := strings.Cut(rec.Body.String(), "</head>")
		if !found || strings.Count(rec.Body.String(), icon) != 1 || !strings.Contains(head, icon) {
			t.Error(path, ": favicon absent de l'en-tête ou déclaré plusieurs fois")
		}
	}
}
