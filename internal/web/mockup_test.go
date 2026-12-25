package web_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
		if strings.Contains(path, "/pieces/") && rec.Header().Get("Content-Security-Policy") != "sandbox" {
			t.Errorf("%s: CSP %q", path, rec.Header().Get("Content-Security-Policy"))
		}
	}
}
