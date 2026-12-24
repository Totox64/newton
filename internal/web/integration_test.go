package web_test

import (
	"html"
	"net/url"
	"slices"
	"strings"
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

func TestInboxCIFilesGate(t *testing.T) {
	t.Parallel()
	h, s, f, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	tk := waiting(t, s, p.ID, "CI", "revue", "cifiles", "relecteur")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.Error = "Fichiers de CI modifiés : .github/workflows/<script>alert(1)</script>.yml"
	})
	body := main(t, do(h, "GET", "/a-traiter", nil).Body.String())
	for _, want := range []string{"Fichiers de CI modifiés", "Vérifie le diff avant d'autoriser", "Autoriser ces changements",
		"Renvoyer au développement", `action="/tickets/1/autoriser-ci"`, `action="/tickets/1/renvoyer"`, "&lt;script&gt;"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
	if strings.Contains(body, "<script>alert") {
		t.Fatal("nom de fichier inséré tel quel")
	}
	rec := do(h, "POST", "/tickets/1/autoriser-ci", url.Values{"retour": {"/a-traiter"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/a-traiter" || !slices.Contains(f.got(), "AllowCIFiles 1") {
		t.Fatal(rec.Code, rec.Header(), f.got())
	}
	f.next = workflow.ErrNotWaiting
	if rec := do(h, "POST", "/tickets/1/autoriser-ci", nil); rec.Code != 422 || !strings.Contains(html.UnescapeString(rec.Body.String()), "n'est pas en attente") {
		t.Fatal(rec.Code)
	}
}

func TestCardStatesIntegration(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	cases := []struct{ step, state, card, status string }{
		{"integration", "idle", "→ intégration", "prêt pour l'intégration"},
		{"integration", "running", "● intégration", "intégration en cours"},
		{"integration", "ci", "⏳ CI en cours", "CI en cours"},
		{"revue", "cifiles", "⏸ fichiers de CI", "fichiers de CI à autoriser"},
		{"termine", "idle", "✓ fusionné", "fusionné"},
	}
	for i, c := range cases {
		waiting(t, s, p.ID, "T"+itoa(int64(i)), c.step, c.state, "")
	}
	board := html.UnescapeString(main(t, do(h, "GET", "/projets/1", nil).Body.String()))
	for i, c := range cases {
		if !strings.Contains(board, c.card) {
			t.Errorf("carte : %q absent", c.card)
		}
		if sheet := html.UnescapeString(main(t, do(h, "GET", "/tickets/"+itoa(int64(i+1)), nil).Body.String())); !strings.Contains(sheet, c.status) {
			t.Errorf("fiche %d : %q absent", i+1, c.status)
		}
	}
}

func TestSheetPRLink(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	tk := waiting(t, s, p.ID, "T", "integration", "ci", "")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.PRNumber, x.PRURL = 3, "https://github.com/a/b/pull/3" })
	if b := main(t, do(h, "GET", "/tickets/1", nil).Body.String()); !strings.Contains(b, `<a href="https://github.com/a/b/pull/3"`) || !strings.Contains(b, "PR #3") {
		t.Fatal("lien de PR absent")
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.PRURL = "javascript:alert(1)" })
	b := main(t, do(h, "GET", "/tickets/1", nil).Body.String())
	if strings.Contains(b, "javascript:") || !strings.Contains(b, "PR #3") {
		t.Fatal("adresse de PR douteuse affichée en lien")
	}
}

func TestSheetLocalIntegration(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "/srv/depots/boutique.git", "main")
	waiting(t, s, p.ID, "T", "integration", "ci", "")
	if b := main(t, do(h, "GET", "/tickets/1", nil).Body.String()); !strings.Contains(b, "intégration locale") {
		t.Fatal("intégration locale non signalée")
	}
}

func TestNoCIBadge(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	for _, path := range []string{"/projets", "/projets/1"} {
		if strings.Contains(main(t, do(h, "GET", path, nil).Body.String()), "sans CI") {
			t.Fatalf("%s : marque sans objet", path)
		}
	}
	s.SetNoCI(p.ID, true)
	for _, path := range []string{"/projets", "/projets/1"} {
		b := main(t, do(h, "GET", path, nil).Body.String())
		if !strings.Contains(b, "sans CI") || !strings.Contains(b, "fusionnés sans contrôle de CI") {
			t.Errorf("%s : marque « sans CI » absente", path)
		}
	}
}

func TestMergeMethodForm(t *testing.T) {
	t.Parallel()
	h, s, f, _ := app(t)
	s.CreateProject("boutique", "u", "main")
	if b := main(t, do(h, "GET", "/projets/1", nil).Body.String()); !strings.Contains(b, `action="/projets/1/fusion"`) || !strings.Contains(b, `value="rebase"`) {
		t.Fatal("choix de la méthode de fusion absent")
	}
	rec := do(h, "POST", "/projets/1/fusion", url.Values{"methode": {"rebase"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/projets/1" || !slices.Contains(f.got(), "SetMergeMethod 1 rebase") {
		t.Fatal(rec.Code, f.got())
	}
	rec = do(h, "POST", "/projets/1/fusion", url.Values{"methode": {"fusion"}})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "squash, merge ou rebase") {
		t.Fatal(rec.Code)
	}
	if rec := do(h, "POST", "/projets/9/fusion", url.Values{"methode": {"merge"}}); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}
