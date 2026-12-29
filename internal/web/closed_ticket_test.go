package web_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"newton/internal/store"
)

// fileLink matches an address of a file of a ticket in a page.
var fileLink = regexp.MustCompile(`/tickets/\d+/(pieces|auditeur|utilisateur|jointes)/`)

// The page of a ticket whose files have all been removed a week after its closing shows no broken image or link.
func TestSheetOfAnExpiredTicket(t *testing.T) {
	t.Parallel()
	h, s, _, data := auditAppData(t)
	with, _ := captured(t, s, data)
	if rec := do(h, "POST", "/tickets/"+itoa(with.ID)+"/valider-proposition", nil); rec.Code >= 400 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	dir := filepath.Join(data, "pieces", itoa(with.ID))
	for _, name := range []string{"maquette.html", "recette.png", "utilisateur/jointe.png", "utilisateur/notes.txt"} {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for part, content := range map[string]string{"design": "TEXTE-DESIGN, voir `maquette.html`", "recette": "TEXTE-RECETTE, voir `recette.png`"} {
		if err := s.PutSection(with.ID, part, content); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.UpdateTicket(with.ID, func(x *store.Ticket) { x.Step = "termine" }); err != nil {
		t.Fatal(err)
	}
	base := "/tickets/" + itoa(with.ID)
	pages := map[string]string{"design": base + "?partie=design", "recette": base + "?partie=recette", "spec": base + "?partie=spec",
		"journal": base + "?partie=journal"}
	all := func() string {
		var b strings.Builder
		for _, path := range pages {
			b.WriteString(proposalPage(t, h, path))
		}
		return b.String()
	}

	wantAll(t, all(), base+"/auditeur/capture.png", base+"/pieces/maquette.html", base+"/pieces/recette.png", "jointe.png", "notes.txt")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	after := all()
	if found := fileLink.FindString(after); found != "" {
		t.Error("lien vers un fichier supprimé :", found)
	}
	for _, gone := range []string{`class="proof"`, "jointe.png", "notes.txt"} {
		if strings.Contains(after, gone) {
			t.Error("encore affiché :", gone)
		}
	}
	wantAll(t, after, "TEXTE-DESIGN", "TEXTE-RECETTE", "maquette.html", "recette.png", "DESCRIPTION-VUE")
	// The database is not changed: the page alone hides the capture.
	if tk, err := s.Ticket(with.ID); err != nil || tk.Capture != store.CaptureName {
		t.Fatal(tk.Capture, err)
	}
}
