package web_test

import (
	"net/url"
	"strings"
	"testing"

	"newton/internal/store"
)

// four prépare un ticket de chaque sorte qui attend l'utilisateur, plus un ticket en cours.
func four(t *testing.T, s *store.Store) (question, spec, recette, arrete store.Ticket) {
	t.Helper()
	p, _ := s.CreateProject("boutique", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	question = waiting(t, s, p.ID, "Login bloqué", "developpement", "question", "developpeur")
	r, _ := s.StartRun(question.ID, sub.ID, "developpeur", "sonnet")
	s.AskQuestion(question.ID, r.ID, "Le blocage dure **15 minutes** ?\n\n- oui\n- non")
	spec = waiting(t, s, p.ID, "Filtre par date", "specification", "validation", "")
	s.PutSection(spec.ID, "spec", "## Besoin\n\nFiltrer la liste.")
	s.PutSection(spec.ID, "architecture", "## Approche\n\nUne fonction pure.")
	recette = waiting(t, s, p.ID, "Recherche", "recette", "validation", "")
	s.PutSection(recette.ID, "recette", "## Recette\n\n1. **Vérifié.**")
	arrete = waiting(t, s, p.ID, "Mode sombre", "revue", "failed", "relecteur")
	s.UpdateTicket(arrete.ID, func(x *store.Ticket) { x.Error = "Plafond de 3 allers-retours atteint" })
	waiting(t, s, p.ID, "Page panier", "developpement", "running", "developpeur")
	return
}

func main(t *testing.T, body string) string {
	t.Helper()
	i, j := strings.Index(body, "<main"), strings.Index(body, "</main>")
	if i < 0 || j < i {
		t.Fatal("contenu absent")
	}
	return body[i:j]
}

func TestInboxListsWhatBlocks(t *testing.T) {
	h, s, _, _ := app(t)
	four(t, s)
	rec := do(h, "GET", "/a-traiter", nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	b := main(t, rec.Body.String())
	for _, want := range []string{"Question · boutique", "Spec à valider · boutique", "Recette à valider · boutique", "Arrêté · boutique",
		"Login bloqué", "Filtre par date", "Recherche", "Mode sombre"} {
		if !strings.Contains(b, want) {
			t.Errorf("%q absent", want)
		}
	}
	if strings.Contains(b, "Page panier") {
		t.Fatal("un ticket en cours n'a rien à faire dans « À traiter »")
	}
	// Le plus proche de la fin d'abord : la recette, puis la revue arrêtée, la question, la spec.
	order := []string{"Recette à valider", "Arrêté", "Question ·", "Spec à valider"}
	last := -1
	for _, label := range order {
		i := strings.Index(b, label)
		if i < last {
			t.Fatalf("%q mal placé", label)
		}
		last = i
	}
	if !strings.Contains(bar(t, rec.Body.String()), "À traiter · 4") {
		t.Fatal("compteur de la barre")
	}
}

func TestInboxDetail(t *testing.T) {
	h, s, _, _ := app(t)
	q, spec, recette, arrete := four(t, s)
	detail := func(tk store.Ticket) string {
		b := main(t, do(h, "GET", "/a-traiter?ticket="+itoa(tk.ID), nil).Body.String())
		i := strings.Index(b, `class="inbox-detail"`)
		if i < 0 {
			t.Fatal("détail absent")
		}
		return b[i:]
	}
	d := detail(q)
	for _, want := range []string{"Login bloqué", "<strong>15 minutes</strong>", "<li>oui</li>", `action="/tickets/` + itoa(q.ID) + `/repondre"`,
		`name="retour" value="/a-traiter"`, "Répondre et relancer", `href="/tickets/` + itoa(q.ID) + `"`, "Ouvrir la fiche", "Développeur"} {
		if !strings.Contains(d, want) {
			t.Errorf("question : %q absent", want)
		}
	}
	d = detail(spec)
	for _, want := range []string{"<h2>Besoin</h2>", "Valider et lancer le développement", "Demander une modification", `value="architecture"`, "Ouvrir la fiche"} {
		if !strings.Contains(d, want) {
			t.Errorf("spec : %q absent", want)
		}
	}
	if strings.Contains(d, `value="design"`) {
		t.Error("spec : le design est proposé alors que le ticket n'en a pas")
	}
	d = detail(recette)
	for _, want := range []string{"<strong>Vérifié.</strong>", "Valider la recette", "Renvoyer au développement"} {
		if !strings.Contains(d, want) {
			t.Errorf("recette : %q absent", want)
		}
	}
	d = detail(arrete)
	for _, want := range []string{"Plafond de 3 allers-retours atteint", "Relancer", `action="/tickets/` + itoa(arrete.ID) + `/relancer"`} {
		if !strings.Contains(d, want) {
			t.Errorf("arrêté : %q absent", want)
		}
	}
	if strings.Contains(d, "Valider") {
		t.Error("arrêté : bouton hors de propos")
	}
}

// Review Focus 3 : le ticket demandé n'attend plus rien, a été annulé, ou n'existe pas.
func TestInboxSelection(t *testing.T) {
	h, s, _, _ := app(t)
	_, _, recette, _ := four(t, s)
	annule := waiting(t, s, 1, "Annulé", "specification", "question", "analyste")
	s.UpdateTicket(annule.ID, func(x *store.Ticket) { x.Archived = true })
	for _, q := range []string{"5", itoa(annule.ID), "999", "abc", ""} {
		rec := do(h, "GET", "/a-traiter?ticket="+q, nil)
		if rec.Code != 200 {
			t.Fatalf("ticket=%s : %d", q, rec.Code)
		}
		b := main(t, rec.Body.String())
		if !strings.Contains(b[strings.Index(b, `class="inbox-detail"`):], "Valider la recette") {
			t.Errorf("ticket=%s : le premier élément n'est pas affiché", q)
		}
		if strings.Contains(b, "Annulé") {
			t.Error("ticket annulé listé")
		}
	}
	_ = recette
}

// Review Focus 5.
func TestInboxEmpty(t *testing.T) {
	h, _, _, _ := app(t)
	rec := do(h, "GET", "/a-traiter", nil)
	b := main(t, rec.Body.String())
	if rec.Code != 200 || !strings.Contains(b, "Rien ne bloque sur toi") || !strings.Contains(b, `href="/projets"`) {
		t.Fatal(rec.Code, b)
	}
}

// Review Focus 4 : l'adresse de retour ne peut mener qu'à une page de Newton.
func TestReturnAddress(t *testing.T) {
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateTicket(p.ID, "feature", "t", "d")
	for back, want := range map[string]string{
		"/a-traiter":              "/a-traiter",
		"/projets/1":              "/projets/1",
		"//exemple.invalid":       "/tickets/1",
		"https://exemple.invalid": "/tickets/1",
		"/\\exemple.invalid":      "/tickets/1",
		"/a-traiter\nLocation: x": "/tickets/1",
		"javascript:alert(1)":     "/tickets/1",
		"":                        "/tickets/1",
		"a-traiter":               "/tickets/1",
	} {
		rec := do(h, "POST", "/tickets/1/valider", url.Values{"retour": {back}})
		if rec.Code != 303 || rec.Header().Get("Location") != want {
			t.Errorf("retour=%q : %d vers %q", back, rec.Code, rec.Header().Get("Location"))
		}
	}
}
