package web_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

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

// L'élément affiché reste le même quand la page se met à jour, même si un ticket plus avancé arrive en tête.
func TestInboxPinsTheShownTicket(t *testing.T) {
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	a := waiting(t, s, p.ID, "Ticket A", "specification", "validation", "")
	rec := do(h, "GET", "/a-traiter", nil)
	path := refreshPath(t, rec.Body.String())
	if path != "/a-traiter?ticket="+itoa(a.ID) {
		t.Fatal("adresse de mise à jour :", path)
	}
	waiting(t, s, p.ID, "Ticket B", "recette", "validation", "")
	b := main(t, do(h, "GET", path, nil).Body.String())
	if detail := b[strings.Index(b, `class="inbox-detail"`):]; !strings.Contains(detail, "Ticket A") || strings.Contains(detail, "Valider la recette") {
		t.Fatal("le détail a changé de ticket")
	}
	// Une fois ce ticket traité, la page montre le suivant.
	s.UpdateTicket(a.ID, func(x *store.Ticket) { x.Step, x.State = "developpement", "idle" })
	if b := main(t, do(h, "GET", path, nil).Body.String()); !strings.Contains(b, "Valider la recette") {
		t.Fatal(b)
	}
	if got := refreshPath(t, do(h, "GET", "/a-traiter", nil).Body.String()); !strings.HasPrefix(got, "/a-traiter?ticket=") {
		t.Fatal(got)
	}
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
		"/a-traiter":                "/a-traiter",
		"/projets/1":                "/projets/1",
		"//exemple.invalid":         "/tickets/1",
		"https://exemple.invalid":   "/tickets/1",
		"/\\exemple.invalid":        "/tickets/1",
		"/a-traiter\nLocation: x":   "/tickets/1",
		"javascript:alert(1)":       "/tickets/1",
		"":                          "/tickets/1",
		"a-traiter":                 "/tickets/1",
		"/\t/exemple.invalid/piege": "/tickets/1", // le navigateur retire la tabulation : il lirait //exemple.invalid
		"/ /exemple.invalid":        "/tickets/1",
		"/a\x00b":                   "/tickets/1",
		"/a-traiter?ticket=3":       "/a-traiter?ticket=3",
		"/tickets/3?partie=spec":    "/tickets/3?partie=spec",
	} {
		rec := do(h, "POST", "/tickets/1/valider", url.Values{"retour": {back}})
		if rec.Code != 303 || rec.Header().Get("Location") != want {
			t.Errorf("retour=%q : %d vers %q", back, rec.Code, rec.Header().Get("Location"))
		}
	}
}

// Un ticket arrêté faute de commit peut être relancé ou renvoyé au développement ; un autre arrêt ne le peut pas.
func TestNoCommitOffersSendBack(t *testing.T) {
	h, s, _, _ := app(t)
	s.CreateProject("boutique", "u", "main")
	nc := waiting(t, s, 1, "Rien", "integration", "failed", "")
	s.UpdateTicket(nc.ID, func(x *store.Ticket) { x.Error = "Le ticket n'a produit aucun commit par rapport à main." })
	other := waiting(t, s, 1, "Autre", "integration", "failed", "")
	s.UpdateTicket(other.ID, func(x *store.Ticket) { x.Error = "La PR #3 a été fermée hors de Newton." })
	has := func(body string, id int64, wants ...string) {
		t.Helper()
		for _, w := range wants {
			if !strings.Contains(body, w) {
				t.Errorf("ticket %d : %q absent", id, w)
			}
		}
	}
	renvoi := func(id int64) string { return `action="/tickets/` + itoa(id) + `/renvoyer"` }
	d := main(t, do(h, "GET", "/a-traiter?ticket="+itoa(nc.ID), nil).Body.String())
	has(d, nc.ID, "Relancer", "Renvoyer au développement", renvoi(nc.ID), "required")
	sheet := main(t, do(h, "GET", "/tickets/"+itoa(nc.ID), nil).Body.String())
	has(sheet, nc.ID, "Relancer", "Renvoyer au développement", renvoi(nc.ID), "Annuler le ticket")
	d = main(t, do(h, "GET", "/a-traiter?ticket="+itoa(other.ID), nil).Body.String())
	if strings.Contains(d, renvoi(other.ID)) || !strings.Contains(d, "Relancer") {
		t.Fatal("renvoi proposé pour un autre arrêt")
	}
	sheet = main(t, do(h, "GET", "/tickets/"+itoa(other.ID), nil).Body.String())
	if strings.Contains(sheet, renvoi(other.ID)) {
		t.Fatal("renvoi proposé sur la fiche d'un autre arrêt")
	}
}

// day donne le jour AAAA-MM-JJ décalé de n jours par rapport à aujourd'hui.
func day(n int) string { return time.Now().AddDate(0, 0, n).Format("2006-01-02") }

func frDay(n int) string { return time.Now().AddDate(0, 0, n).Format("02/01/2006") }

func TestInboxAlertsExpiry(t *testing.T) {
	h, s, _, _ := app(t)
	s.AddSubscription("stable", "t1", day(300))
	s.AddSubscription("perso", "t2", day(5))
	// Aucune tâche : le bloc d'alertes est quand même là, pour le deuxième abonnement.
	body := main(t, do(h, "GET", "/a-traiter", nil).Body.String())
	for _, want := range []string{`class="alerts"`, "perso", frDay(5), "dans 5 jours", `href="/reglages"`, "Remplacer le token"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q dans %s", want, body)
		}
	}
	if strings.Contains(body, "stable") {
		t.Error("abonnement sans échéance proche signalé")
	}
	// Avec des tâches : le bloc est aussi au-dessus de la liste.
	four(t, s)
	body = main(t, do(h, "GET", "/a-traiter", nil).Body.String())
	if !strings.Contains(body, `class="alerts"`) || strings.Index(body, `class="alerts"`) > strings.Index(body, `class="inbox"`) {
		t.Error("alertes absentes ou sous la liste")
	}
	// La barre du haut prévient sur toutes les pages.
	if b := do(h, "GET", "/projets", nil).Body.String(); !strings.Contains(b, "perso expire bientôt") {
		t.Error("pastille de la barre")
	}
}

func TestInboxExpiredReplacesWarning(t *testing.T) {
	h, s, _, _ := app(t)
	s.AddSubscription("ancien", "t", day(-2))
	body := main(t, do(h, "GET", "/a-traiter", nil).Body.String())
	if !strings.Contains(body, "expiré") || !strings.Contains(body, frDay(-2)) || strings.Contains(body, "expire le") {
		t.Fatal(body)
	}
	if b := do(h, "GET", "/projets", nil).Body.String(); !strings.Contains(b, "ancien expiré") {
		t.Error("pastille de la barre")
	}
}

func TestInboxNoAlertFarFromExpiry(t *testing.T) {
	h, s, _, _ := app(t)
	s.AddSubscription("a", "t", day(30))
	if body := main(t, do(h, "GET", "/a-traiter", nil).Body.String()); strings.Contains(body, `class="alerts"`) {
		t.Fatal(body)
	}
}
