package web_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"newton/internal/store"
)

// inOrder fails unless every string is in body, in this order.
func inOrder(t *testing.T, body string, want ...string) {
	t.Helper()
	at := 0
	for _, s := range want {
		i := strings.Index(body[at:], s)
		if i < 0 {
			t.Fatalf("%q absent ou mal placé :\n%s", s, body)
		}
		at += i + len(s)
	}
}

var passDate = `\d\d/\d\d \d\d:\d\d`

func TestSheetShowsEveryPass(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	for _, c := range []string{"**premier** texte", "**deuxième** texte", "**troisième** texte"} {
		s.PutSection(tk.ID, "developpement", c)
	}
	b := main(t, do(h, "GET", "/tickets/1?partie=developpement", nil).Body.String())
	inOrder(t, b,
		`<p class="pass-label"><b>Passe 3</b> · `, ` · changements depuis la passe 2</p>`,
		`<strong>troisième</strong>`,
		`<div class="passes-old">`,
		`<details class="pass" id="passe-1-developpement-2">`, `<strong>deuxième</strong>`,
		`<details class="pass" id="passe-1-developpement-1">`, `<strong>premier</strong>`)
	for _, summary := range []string{
		`<summary>Passe 2 · ` + passDate + ` · changements depuis la passe 1</summary>`,
		`<summary>Passe 1 · ` + passDate + ` · complète</summary>`,
	} {
		if !regexp.MustCompile(summary).MatchString(b) {
			t.Errorf("intitulé absent : %s\n%s", summary, b)
		}
	}
}

func TestSheetSinglePassIsUnchanged(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "spec", "Texte.")
	b := main(t, do(h, "GET", "/tickets/1?partie=spec", nil).Body.String())
	for _, bad := range []string{"pass-label", `class="pass"`, "passes-old", "Passe 1"} {
		if strings.Contains(b, bad) {
			t.Errorf("%q présent avec une seule passe", bad)
		}
	}
}

func TestSheetAcceptancePasses(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := sheet(t, s)
	s.CreateSubscription("perso", "tok")
	for _, v := range []string{"retour", "ok"} {
		s.PutSection(tk.ID, "recette", "recette "+v)
		r, _ := s.StartRun(tk.ID, 1, "testeur", "sonnet")
		s.FinishRun(r.ID, "done", store.RunOutcome{Verdict: v})
	}
	dir := fe.PiecesDir(1)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "critere-1.png"), []byte("png"), 0o644)
	b := main(t, do(h, "GET", "/tickets/1?partie=recette", nil).Body.String())
	inOrder(t, b, "Verdict du Testeur : conforme", "Passe 2", "recette ok", `id="passe-1-recette-1"`, "recette retour", "</details>",
		`<img src="/tickets/1/pieces/critere-1.png"`)
}

func TestSheetPartToRedoKeepsItsPasses(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "spec", "spec")
	s.PutSection(tk.ID, "architecture", "ancienne archi")
	s.DeleteSections(tk.ID, "architecture")
	tab := regexp.MustCompile(`<a class="tab todo[^"]*" href="/tickets/1\?partie=architecture"`)
	for _, c := range []struct{ state, agent, wait string }{
		{"idle", "", "Pas encore écrite."},
		{"running", "architecte", "travaille sur la partie Architecture"},
	} {
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "specification", c.state, c.agent })
		b := main(t, do(h, "GET", "/tickets/1?partie=architecture", nil).Body.String())
		if !tab.MatchString(b) {
			t.Fatalf("%s : onglet non cliquable ou marqué écrit :\n%s", c.state, b)
		}
		inOrder(t, b, c.wait, `<details class="pass" id="passe-1-architecture-1">`, "ancienne archi")
		if strings.Contains(b, "pass-label") {
			t.Fatal("ligne de passe principale sur une partie à refaire")
		}
	}
}

func TestSheetPassIdsAreUniqueAndStable(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.PutSection(tk.ID, "revue", "un")
	s.PutSection(tk.ID, "revue", "deux")
	ids := func() map[string]int {
		b := main(t, do(h, "GET", "/tickets/1?partie=revue", nil).Body.String())
		out := map[string]int{}
		for _, m := range regexp.MustCompile(`\sid="([^"]+)"`).FindAllStringSubmatch(b, -1) {
			out[m[1]]++
		}
		return out
	}
	before := ids()
	s.PutSection(tk.ID, "revue", "trois")
	after := ids()
	for id, n := range after {
		if n != 1 {
			t.Errorf("identifiant %q répété %d fois", id, n)
		}
	}
	if before["passe-1-revue-1"] != 1 || after["passe-1-revue-1"] != 1 || after["passe-1-revue-2"] != 1 {
		t.Fatal(before, after)
	}
}
