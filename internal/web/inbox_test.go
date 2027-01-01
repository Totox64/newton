package web_test

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	h, _, _, _ := app(t)
	rec := do(h, "GET", "/a-traiter", nil)
	b := main(t, rec.Body.String())
	if rec.Code != 200 || !strings.Contains(b, "Rien ne bloque sur toi") || !strings.Contains(b, `href="/projets"`) {
		t.Fatal(rec.Code, b)
	}
}

// Review Focus 4 : l'adresse de retour ne peut mener qu'à une page de Newton.
func TestReturnAddress(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	h, s, _, _ := app(t)
	s.AddSubscription("a", "t", day(30))
	if body := main(t, do(h, "GET", "/a-traiter", nil).Body.String()); strings.Contains(body, `class="alerts"`) {
		t.Fatal(body)
	}
}

// detailOf rend le détail d'« À traiter » pour un ticket.
func detailOf(t *testing.T, h http.Handler, id int64) string {
	t.Helper()
	b := main(t, do(h, "GET", "/a-traiter?ticket="+itoa(id), nil).Body.String())
	i := strings.Index(b, `class="inbox-detail"`)
	if i < 0 {
		t.Fatal("détail absent")
	}
	return b[i:]
}

// specToValidate prépare un ticket dont la spec attend une validation, avec les pièces nommées.
func specToValidate(t *testing.T, s *store.Store, fe *fakeEngine, sections []string, pieces ...string) store.Ticket {
	t.Helper()
	p, _ := s.CreateProject("boutique", "u", "main")
	tk := waiting(t, s, p.ID, "Filtre par date", "specification", "validation", "")
	for _, part := range sections {
		s.PutSection(tk.ID, part, "Texte de la partie "+part+".")
	}
	writePieces(t, fe, tk.ID, pieces...)
	return tk
}

func writePieces(t *testing.T, fe *fakeEngine, id int64, names ...string) {
	t.Helper()
	dir := fe.PiecesDir(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// decisionStays vérifie que le bloc de décision d'une spec et le lien vers la fiche sont là.
func decisionStays(t *testing.T, d string, id int64) {
	t.Helper()
	for _, want := range []string{"Valider et lancer le développement", "Demander une modification", `href="/tickets/` + itoa(id) + `">Ouvrir la fiche`} {
		if !strings.Contains(d, want) {
			t.Errorf("%q absent", want)
		}
	}
}

func TestInboxSpecShowsEverythingValidated(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := specToValidate(t, s, fe, []string{"spec", "design", "architecture", "developpement"}, "maquette.html", "etats.html", "capture.png")
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.TouchesUI = true }) // a ticket with a design: architecture stop
	d := detailOf(t, h, tk.ID)
	n := itoa(tk.ID)
	last := -1
	for _, want := range []string{
		`<details class="lire" id="lire-spec-` + n + `">`, "<b>Spec</b>", "Texte de la partie spec.",
		`<details class="lire" id="lire-design-` + n + `">`, "<b>Design</b>", "2 maquettes et fichiers", "Texte de la partie design.", "<h2>Maquettes et fichiers</h2>",
		`<details class="lire" id="lire-architecture-` + n + `" open>`, "<b>Architecture</b>", "Texte de la partie architecture.",
		"Valider et lancer le développement",
	} {
		i := strings.Index(d, want)
		if i <= last {
			t.Fatalf("%q absent ou mal placé :\n%s", want, d)
		}
		last = i
	}
	for _, name := range []string{"maquette.html", "etats.html"} {
		if want := `<a href="/tickets/` + n + `/pieces/` + name + `" target="_blank"`; !strings.Contains(d, want) {
			t.Errorf("%q absent", want)
		}
	}
	for _, bad := range []string{"capture.png", "Texte de la partie developpement."} {
		if strings.Contains(d, bad) {
			t.Errorf("%q ne doit pas être affiché", bad)
		}
	}
	decisionStays(t, d, tk.ID)
}

func TestInboxSpecWithoutDesign(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := specToValidate(t, s, fe, []string{"spec", "architecture"}, "notes.txt")
	d := detailOf(t, h, tk.ID)
	for _, want := range []string{"lire-spec-", "lire-architecture-", "Texte de la partie spec.", "Texte de la partie architecture."} {
		if !strings.Contains(d, want) {
			t.Errorf("%q absent", want)
		}
	}
	for _, bad := range []string{"lire-design-", "<b>Design</b>", "Maquettes et fichiers", "notes.txt"} {
		if strings.Contains(d, bad) {
			t.Errorf("%q ne doit pas être affiché", bad)
		}
	}
	decisionStays(t, d, tk.ID)
}

func TestInboxSpecDesignFileCount(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := specToValidate(t, s, fe, []string{"spec", "design", "architecture"}, "capture.png")
	d := detailOf(t, h, tk.ID)
	if !strings.Contains(d, "lire-design-") || strings.Contains(d, "Maquettes et fichiers") || strings.Contains(d, "maquette ou fichier") || strings.Contains(d, "maquettes et fichiers") {
		t.Fatal("sans fichier, ni intitulé ni compteur :\n" + d)
	}
	decisionStays(t, d, tk.ID)
	writePieces(t, fe, tk.ID, "maquette.html")
	if d := detailOf(t, h, tk.ID); !strings.Contains(d, "1 maquette ou fichier<") {
		t.Fatal(d)
	}
}

// recetteToValidate prépare un ticket dont la recette attend une validation ; verdict vide = aucun passage du Testeur.
func recetteToValidate(t *testing.T, s *store.Store, fe *fakeEngine, verdict string, pieces ...string) store.Ticket {
	t.Helper()
	p, _ := s.CreateProject("boutique", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	tk := waiting(t, s, p.ID, "Recherche", "recette", "validation", "")
	s.PutSection(tk.ID, "spec", "Texte de la partie spec.")
	s.PutSection(tk.ID, "design", "Texte de la partie design.")
	s.PutSection(tk.ID, "recette", "Texte de la recette.")
	if verdict != "" {
		r, _ := s.StartRun(tk.ID, sub.ID, "testeur", "sonnet")
		s.FinishRun(r.ID, "done", store.RunOutcome{Verdict: verdict})
	}
	writePieces(t, fe, tk.ID, pieces...)
	return tk
}

func TestInboxRecetteShowsVerdictTextAndShots(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := recetteToValidate(t, s, fe, "ok", "critere-1.png", "maquette.html")
	d := detailOf(t, h, tk.ID)
	piece := "/tickets/" + itoa(tk.ID) + "/pieces/critere-1.png"
	last := -1
	for _, want := range []string{`<p class="verdict ok">Verdict du Testeur : conforme</p>`, "Texte de la recette.", "<h2>Captures d'écran</h2>",
		`<a href="` + piece + `" target="_blank"`, `<img src="` + piece + `"`, "Valider la recette", "Renvoyer au développement", "Ouvrir la fiche"} {
		i := strings.Index(d, want)
		if i <= last {
			t.Fatalf("%q absent ou mal placé :\n%s", want, d)
		}
		last = i
	}
	for _, bad := range []string{"maquette.html", "lire-", "Texte de la partie spec.", "Texte de la partie design."} {
		if strings.Contains(d, bad) {
			t.Errorf("%q ne doit pas être affiché", bad)
		}
	}
}

func TestInboxRecetteNotConformAndWithoutShots(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := recetteToValidate(t, s, fe, "retour")
	d := detailOf(t, h, tk.ID)
	if !strings.Contains(d, `<p class="verdict back">Verdict du Testeur : non conforme</p>`) {
		t.Error("verdict non conforme absent :", d)
	}
	if strings.Contains(d, "Captures d") {
		t.Error("intitulé des captures affiché sans capture")
	}
}

func TestInboxRecetteWithoutVerdict(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := recetteToValidate(t, s, fe, "")
	d := detailOf(t, h, tk.ID)
	if strings.Contains(d, "verdict") || strings.Contains(d, "Verdict du Testeur") || !strings.Contains(d, "Texte de la recette.") {
		t.Fatal(d)
	}
}

// Les autres éléments d'« À traiter » gardent leur détail, même quand le ticket a des parties et des pièces.
func TestInboxOtherDetailsUnchanged(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	question := waiting(t, s, p.ID, "Question", "specification", "question", "architecte")
	r, _ := s.StartRun(question.ID, sub.ID, "testeur", "sonnet")
	s.FinishRun(r.ID, "done", store.RunOutcome{Verdict: "ok"})
	s.AskQuestion(question.ID, r.ID, "Laquelle ?")
	arrete := waiting(t, s, p.ID, "Arrêt", "revue", "failed", "relecteur")
	for _, tk := range []store.Ticket{question, arrete} {
		for _, part := range []string{"spec", "design", "architecture", "recette"} {
			s.PutSection(tk.ID, part, "Texte de la partie "+part+".")
		}
		writePieces(t, fe, tk.ID, "maquette.html", "capture.png")
		d := detailOf(t, h, tk.ID)
		for _, bad := range []string{"lire-", "Texte de la partie", "/pieces/", "Verdict du Testeur"} {
			if strings.Contains(d, bad) {
				t.Errorf("ticket %d : %q ne doit pas être affiché", tk.ID, bad)
			}
		}
	}
}

// Après une décision prise depuis « À traiter », on y revient.
func TestInboxDecisionsReturnToInbox(t *testing.T) {
	t.Parallel()
	for action, step := range map[string]string{"valider": "specification", "modifier": "specification", "renvoyer": "recette"} {
		h, s, _, _ := app(t)
		p, _ := s.CreateProject("boutique", "u", "main")
		tk := waiting(t, s, p.ID, "t", step, "validation", "")
		s.PutSection(tk.ID, "spec", "s")
		s.PutSection(tk.ID, "architecture", "a")
		rec := do(h, "POST", "/tickets/"+itoa(tk.ID)+"/"+action, url.Values{"retour": {"/a-traiter"}, "part": {"spec"}, "comment": {"c"}})
		if rec.Code != 303 || rec.Header().Get("Location") != "/a-traiter" {
			t.Errorf("%s : %d vers %q", action, rec.Code, rec.Header().Get("Location"))
		}
	}
}

// shotsBlock is the « Captures d'écran » block of a page, up to the decision or the end of the page.
func shotsBlock(page string) string {
	i := strings.Index(page, "<h2>Captures d'écran</h2>")
	if i < 0 {
		return ""
	}
	page = page[i:]
	for _, end := range []string{`<div id="decision"`, "<section", "</section>", "</main>"} {
		if j := strings.Index(page, end); j >= 0 {
			page = page[:j]
		}
	}
	return strings.TrimSpace(page)
}

// sheetShots is the block of captures of the recette tab of a sheet.
func sheetShots(t *testing.T, h http.Handler, id int64) string {
	t.Helper()
	rec := do(h, "GET", "/tickets/"+itoa(id)+"?partie=recette", nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	return shotsBlock(main(t, rec.Body.String()))
}

// wantGroups checks the captures shown first and those folded away, in order, and the label of the fold.
func wantGroups(t *testing.T, block string, id int64, shown []string, label string, folded []string) {
	t.Helper()
	first, fold, ok := strings.Cut(block, `<details class="more-shots" id="autres-captures-`+itoa(id)+`">`)
	if ok != (label != "") || strings.Contains(first, "more-shots") {
		t.Fatalf("fold: got %v, want %q:\n%s", ok, label, block)
	}
	if ok && !strings.Contains(fold, "<summary>"+label+"</summary>") {
		t.Errorf("label %q missing:\n%s", label, fold)
	}
	for _, g := range []struct {
		html  string
		names []string
	}{{first, shown}, {fold, folded}} {
		var got []string
		for _, part := range strings.Split(g.html, "<figcaption>")[1:] {
			name, _, _ := strings.Cut(part, "</figcaption>")
			got = append(got, name)
		}
		if !slices.Equal(got, g.names) {
			t.Errorf("captures %q, want %q:\n%s", got, g.names, block)
		}
	}
}

func TestRecetteShowsCitedShotsFirst(t *testing.T) {
	t.Parallel()
	pieces := []string{"a.png", "b.png", "c.png"}
	for _, c := range []struct {
		name, report string
		shown        []string
		label        string
		folded       []string
	}{
		{"mixed", "Preuve : `b.png`.", []string{"b.png"}, "2 autres captures", []string{"a.png", "c.png"}},
		{"one other", "`c.png` et `a.png`", []string{"a.png", "c.png"}, "1 autre capture", []string{"b.png"}},
		{"none cited", "Aucune preuve.", pieces, "", nil},
		{"all cited", "Preuves : `*.png`", pieces, "", nil},
	} {
		h, s, fe, _ := app(t)
		tk := recetteToValidate(t, s, fe, "ok", pieces...)
		s.PutSection(tk.ID, "recette", c.report)
		d := detailOf(t, h, tk.ID)
		block := shotsBlock(d)
		t.Log(c.name)
		wantGroups(t, block, tk.ID, c.shown, c.label, c.folded)
		if got := sheetShots(t, h, tk.ID); got != block {
			t.Errorf("%s: the sheet and the inbox differ:\n%s\n---\n%s", c.name, got, block)
		}
		if strings.Index(d, "<h2>Captures d'écran</h2>") > strings.Index(d, "Valider la recette") {
			t.Errorf("%s: captures after the decision", c.name)
		}
	}
}

func TestRecetteCitationOfAnOldPassIsFolded(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	tk := recetteToValidate(t, s, fe, "ok", "a.png", "b.png")
	s.PutSection(tk.ID, "recette", "Passe 1 : `a.png`.")
	s.PutSection(tk.ID, "recette", "Passe 2 : `b.png`.")
	block := shotsBlock(detailOf(t, h, tk.ID))
	wantGroups(t, block, tk.ID, []string{"b.png"}, "1 autre capture", []string{"a.png"})
	if got := sheetShots(t, h, tk.ID); got != block {
		t.Errorf("the sheet and the inbox differ:\n%s\n---\n%s", got, block)
	}
}

func TestSheetFoldsOtherShotsAfterTheRecette(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"integration", "termine"} {
		h, s, fe, _ := app(t)
		tk := recetteToValidate(t, s, fe, "ok", "a.png", "b.png")
		s.PutSection(tk.ID, "recette", "`a.png`")
		s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State = step, "waiting" })
		t.Log(step)
		wantGroups(t, sheetShots(t, h, tk.ID), tk.ID, []string{"a.png"}, "1 autre capture", []string{"b.png"})
	}
}
