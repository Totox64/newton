package web_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"newton/internal/store"
)

// pieceHref finds the addresses of the links written in the text of a part.
var pieceHref = regexp.MustCompile(`<a class="piece" href="([^"]*)"`)

func TestSheetLinksPieceNamesInEveryPart(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := sheet(t, s)
	writePieces(t, fe, tk.ID, "critere-1.png")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = "recette" })
	want := `href="/tickets/1/pieces/critere-1.png"`
	for _, part := range []string{"spec", "design", "architecture", "developpement", "revue", "recette"} {
		s.PutSection(tk.ID, part, "Ancienne : `critere-1.png`.")
		s.PutSection(tk.ID, part, "Actuelle : `critere-1.png`.")
		b := main(t, do(h, "GET", "/tickets/1?partie="+part, nil).Body.String())
		old := strings.Index(b, `class="passes-old"`)
		if old < 0 {
			t.Fatalf("%s : passe précédente absente", part)
		}
		for where, html := range map[string]string{"partie affichée": b[:old], "passe précédente": b[old:]} {
			if !strings.Contains(html, `<a class="piece" `+want) {
				t.Errorf("%s, %s : lien absent", part, where)
			}
		}
	}
}

func TestSheetLinksOnlyPiecesOfAgents(t *testing.T) {
	t.Parallel()
	h, s, fe, data := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "feature", "Filtre", "Demande : `critere-1.png`.")
	writePieces(t, fe, tk.ID, "critere-1.png", "bug #12.png", ".cache")
	dir := fe.PiecesDir(tk.ID)
	for _, sub := range []string{"utilisateur", store.CaptureSub} {
		os.MkdirAll(filepath.Join(dir, sub), 0o755)
	}
	os.WriteFile(filepath.Join(dir, "utilisateur", "jointe.png"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, store.CaptureSub, store.CaptureName), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(data, "secret.txt"), []byte("non"), 0o644)
	os.Symlink(filepath.Join(data, "secret.txt"), filepath.Join(dir, "lien.png"))
	s.PutSection(tk.ID, "spec", "`jointe.png` `"+store.CaptureName+"` `.cache` `lien.png` `utilisateur` `bug #12.png`")
	b := main(t, do(h, "GET", "/tickets/1?partie=spec", nil).Body.String())
	got := pieceHref.FindAllStringSubmatch(b, -1)
	link := "/tickets/1/pieces/bug%20%2312.png"
	if len(got) != 1 || got[0][1] != link {
		t.Fatal("un seul lien attendu, vers bug #12.png :", got)
	}
	if rec := do(h, "GET", link, nil); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
}

func TestInboxLinksPieceNames(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	parts := []string{"spec", "design", "architecture"}
	tk := specToValidate(t, s, fe, parts, "critere-1.png")
	for _, part := range parts {
		s.PutSection(tk.ID, part, "Voir `critere-1.png`.")
	}
	want := `<a class="piece" href="/tickets/` + itoa(tk.ID) + `/pieces/critere-1.png"`
	if d := detailOf(t, h, tk.ID); strings.Count(d, want) != 3 {
		t.Fatal("spec : un lien par partie attendu :\n" + d)
	}
	s.PutSection(tk.ID, "recette", "Preuve : `critere-1.png`.")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step = "recette" })
	if d := detailOf(t, h, tk.ID); strings.Count(d, want) != 1 {
		t.Fatal("recette : lien attendu :\n" + d)
	}
}

func TestInboxSpecWithoutDesignLinksPiecesWithoutListingThem(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := specToValidate(t, s, fe, []string{"spec"}, "notes.txt")
	s.PutSection(tk.ID, "spec", "Voir `notes.txt`.")
	d := detailOf(t, h, tk.ID)
	if !strings.Contains(d, `<a class="piece" href="/tickets/`+itoa(tk.ID)+`/pieces/notes.txt"`) || strings.Contains(d, "Maquettes et fichiers") {
		t.Fatal(d)
	}
}

// The links written in a text are counted like the other openings of a piece, on the screen they are on.
func TestPieceLinksInTextAreMarked(t *testing.T) {
	t.Parallel()
	h, s, fe := usageApp(t, &memSink{})
	_, tk, _ := seed(t, s)
	writePieces(t, fe, tk.ID, "cahier.pdf")
	s.PutSection(tk.ID, "recette", "Preuve : `cahier.pdf`.")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "recette", "validation", "" })
	link := fmt.Sprintf(`<a class="piece" href="/tickets/%d/pieces/cahier.pdf" target="_blank" rel="noopener" data-usage="ouvrir_piece">`, tk.ID)
	for path, screen := range map[string]string{
		fmt.Sprintf("/tickets/%d?partie=recette", tk.ID): "fiche",
		fmt.Sprintf("/a-traiter?ticket=%d", tk.ID):       "a_traiter",
	} {
		body := bodyOf(h, path)
		for _, want := range []string{link, `data-ecran="` + screen + `"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s : %q absent", path, want)
			}
		}
	}
}
