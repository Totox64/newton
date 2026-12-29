package web_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// A piece of a ticket is framed by its sheet: only that route lets a page of Newton frame its answer.
func TestPieceFrameHeaders(t *testing.T) {
	t.Parallel()
	h, s, _, data := auditAppData(t)
	tk, _ := captured(t, s, data)
	dir := filepath.Join(data, "pieces", itoa(tk.ID))
	for _, path := range []string{"maquette.html", "utilisateur/jointe.html"} {
		full := filepath.Join(dir, path)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte("x"), 0o644)
	}
	base := "/tickets/" + itoa(tk.ID)
	for path, want := range map[string]string{
		base + "/pieces/maquette.html":          "SAMEORIGIN",
		base + "/jointes/jointe.html":           "DENY",
		base + "/auditeur/" + store.CaptureName: "DENY",
		base:                                    "DENY",
		"/a-traiter":                            "DENY",
	} {
		rec := do(h, "GET", path, nil)
		if rec.Code != 200 || rec.Header().Get("X-Frame-Options") != want {
			t.Errorf("%s: %d %q, want %s", path, rec.Code, rec.Header().Get("X-Frame-Options"), want)
		}
		if strings.Contains(path, "/pieces/") && rec.Header().Get("Content-Security-Policy") != "sandbox allow-scripts" {
			t.Errorf("%s: CSP %q", path, rec.Header().Get("Content-Security-Policy"))
		}
	}
}

// Only the HTML pages written by the agents run their scripts, isolated from Newton: every other piece keeps the full
// sandbox.
func TestOnlyAgentPagesRunScripts(t *testing.T) {
	t.Parallel()
	h, s, _, data := auditAppData(t)
	tk, _ := captured(t, s, data)
	dir := filepath.Join(data, "pieces", itoa(tk.ID))
	base := "/tickets/" + itoa(tk.ID)
	want := map[string]string{
		"/pieces/a.html":                 "sandbox allow-scripts",
		"/pieces/b.htm":                  "sandbox allow-scripts",
		"/pieces/c.HTM":                  "sandbox allow-scripts",
		"/pieces/d.svg":                  "sandbox",
		"/pieces/e.txt":                  "sandbox",
		"/pieces/f.png":                  "sandbox",
		"/jointes/g.html":                "sandbox",
		"/auditeur/" + store.CaptureName: "sandbox",
	}
	for _, path := range []string{"a.html", "b.htm", "c.HTM", "d.svg", "e.txt", "f.png", "utilisateur/g.html"} {
		full := filepath.Join(dir, path)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte("x"), 0o644)
	}
	for path, csp := range want {
		rec := do(h, "GET", base+path, nil)
		if got := rec.Header().Get("Content-Security-Policy"); rec.Code != 200 || got != csp {
			t.Errorf("%s: %d %q, want %q", path, rec.Code, got, csp)
		}
	}
}

// Each HTML piece is read in place, in a sandboxed frame, on the sheet and in « À traiter »; other files stay links.
func TestMockupsShownInPlace(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := specToValidate(t, s, fe, []string{"spec", "design"}, "maquette.html", "Etats a#b.HTM", "notes.txt", "capture.png")
	stamp := time.Unix(1700000000, 5)
	if err := os.Chtimes(filepath.Join(fe.PiecesDir(tk.ID), "maquette.html"), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	base := "/tickets/" + itoa(tk.ID) + "/pieces/"
	for screen, b := range map[string]string{
		"fiche":     main(t, do(h, "GET", "/tickets/"+itoa(tk.ID)+"?partie=design", nil).Body.String()),
		"à traiter": detailOf(t, h, tk.ID),
	} {
		if n := strings.Count(b, `<figure class="mock">`); n != 2 || strings.Count(b, "<iframe") != 2 {
			t.Fatalf("%s: %d cadres\n%s", screen, n, b)
		}
		for _, want := range []string{
			"<h2>Maquettes et fichiers</h2>",
			`<a href="` + base + `maquette.html" target="_blank" rel="noopener" data-usage="ouvrir_piece">Ouvrir dans sa propre page ↗</a>`,
			`<a href="` + base + `Etats%20a%23b.HTM" target="_blank" rel="noopener" data-usage="ouvrir_piece">Ouvrir dans sa propre page ↗</a>`,
			`<iframe sandbox="allow-scripts" title="Maquette maquette.html" src="` + base + `maquette.html?v=1700000000000000005"></iframe>`,
			`<iframe sandbox="allow-scripts" title="Maquette Etats a#b.HTM" src="` + base + `Etats%20a%23b.HTM?v=`,
		} {
			if !strings.Contains(b, want) {
				t.Errorf("%s: %q absent\n%s", screen, want, b)
			}
		}
		list := regexp.MustCompile(`(?s)<ul class="files">.*?</ul>`).FindString(b)
		if strings.Count(list, "<li>") != 1 || !strings.Contains(list, ">notes.txt</a>") {
			t.Errorf("%s: liste %q", screen, list)
		}
		if strings.Contains(b, "claude.ai") {
			t.Errorf("%s: adresse claude.ai", screen)
		}
	}
	if d := detailOf(t, h, tk.ID); !strings.Contains(d, "3 maquettes et fichiers") {
		t.Error("le compteur doit compter maquettes et fichiers :\n" + d)
	}
}

// Without an HTML piece there is no frame; with mockups only there is no empty list.
func TestMockupsNoEmptyBlock(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := specToValidate(t, s, fe, []string{"spec", "design"}, "notes.txt")
	screens := func() []string {
		return []string{main(t, do(h, "GET", "/tickets/"+itoa(tk.ID)+"?partie=design", nil).Body.String()), detailOf(t, h, tk.ID)}
	}
	for _, b := range screens() {
		if strings.Contains(b, "<iframe") || strings.Contains(b, `class="mock"`) || !strings.Contains(b, `<ul class="files">`) {
			t.Error("cadre sans pièce HTML, ou liste absente :\n" + b)
		}
	}
	os.Remove(filepath.Join(fe.PiecesDir(tk.ID), "notes.txt"))
	writePieces(t, fe, tk.ID, "maquette.html")
	for _, b := range screens() {
		if !strings.Contains(b, "<iframe") || strings.Contains(b, `class="files"`) {
			t.Error("cadre absent, ou liste vide :\n" + b)
		}
	}
}
