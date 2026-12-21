package web_test

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/web"
)

// row rend la ligne du tableau des projets qui porte ce nom, sans ses balises.
func row(t *testing.T, body, project string) string {
	t.Helper()
	for _, tr := range strings.Split(body, "<tr")[1:] {
		if strings.Contains(tr, ">"+project+"<") {
			return strings.Join(strings.Fields(regexp.MustCompile(`<[^>]+>`).ReplaceAllString("<tr"+tr, " ")), " ")
		}
	}
	t.Fatalf("ligne du projet %s absente", project)
	return ""
}

func TestOverviewCounts(t *testing.T) {
	h, s, _, _ := app(t)
	s.CreateSubscription("a", "tok")
	a, _ := s.CreateProject("boutique", "u", "main")
	b, _ := s.CreateProject("vitrine", "u", "main")
	c, _ := s.CreateProject("calme", "u", "main")
	waiting(t, s, a.ID, "t1", "backlog", "idle", "")
	waiting(t, s, a.ID, "t2", "backlog", "idle", "")
	waiting(t, s, a.ID, "t3", "specification", "running", "analyste")
	waiting(t, s, a.ID, "t4", "developpement", "running", "developpeur")
	waiting(t, s, a.ID, "t5", "integration", "idle", "")
	annule := waiting(t, s, a.ID, "t6", "revue", "idle", "relecteur")
	s.UpdateTicket(annule.ID, func(x *store.Ticket) { x.Archived = true })
	waiting(t, s, b.ID, "t7", "recette", "validation", "")
	waiting(t, s, b.ID, "t8", "revue", "running", "relecteur")
	waiting(t, s, c.ID, "t9", "recette", "validation", "")
	body := main(t, do(h, "GET", "/projets", nil).Body.String())
	// Colonnes : Backlog, Spec, Dév, Revue, Recette, Intégr., puis « en ce moment ».
	if got := row(t, body, "boutique"); !strings.Contains(got, "boutique 2 1 1 0 0 1 ● 2 agents actifs") {
		t.Fatal(got)
	}
	if got := row(t, body, "vitrine"); !strings.Contains(got, "vitrine 0 0 0 1 1 0 ● 1 agent actif") {
		t.Fatal(got)
	}
	if got := row(t, body, "calme"); !strings.Contains(got, "calme 0 0 0 0 1 0 1 à traiter") {
		t.Fatal(got)
	}
	if !strings.Contains(body, `href="/projets/1"`) {
		t.Fatal("pas de lien vers le Kanban")
	}
	// Quota atteint : un projet dont des tickets attendent leur tour le dit.
	d, _ := s.CreateProject("attente", "u", "main")
	waiting(t, s, d.ID, "t10", "developpement", "idle", "developpeur")
	until := time.Now().Add(time.Hour)
	s.SetExhaustedUntil(1, until.Unix())
	body = main(t, do(h, "GET", "/projets", nil).Body.String())
	if got := row(t, body, "attente"); !strings.Contains(got, "⏳ quota, reprise "+until.Format("15:04")) {
		t.Fatal(got)
	}
}

// Review Focus 5.
func TestOverviewEmpty(t *testing.T) {
	h, s, _, _ := app(t)
	body := main(t, do(h, "GET", "/projets", nil).Body.String())
	if !strings.Contains(body, "Aucun projet") || !regexp.MustCompile(`<details[^>]*\sopen`).MatchString(body) {
		t.Fatal(body)
	}
	if !strings.Contains(body, "Aucun abonnement") || !strings.Contains(body, `href="/reglages"`) {
		t.Fatal("avertissement d'abonnement absent")
	}
	s.CreateSubscription("a", "tok")
	s.CreateProject("p", "u", "main")
	body = main(t, do(h, "GET", "/projets", nil).Body.String())
	if strings.Contains(body, "Aucun abonnement") || strings.Contains(body, "Aucun projet") || regexp.MustCompile(`<details[^>]*\sopen`).MatchString(body) {
		t.Fatal(body)
	}
}

// column rend le contenu d'une colonne du Kanban.
func column(t *testing.T, body, step string) string {
	t.Helper()
	i := strings.Index(body, `data-step="`+step+`"`)
	if i < 0 {
		t.Fatalf("colonne %s absente", step)
	}
	rest := body[i:]
	if j := strings.Index(rest[1:], `data-step="`); j >= 0 {
		rest = rest[:j+1]
	}
	return rest
}

func TestKanbanColumnsAndCards(t *testing.T) {
	h, s, _, _ := app(t)
	s.CreateSubscription("a", "tok")
	p, _ := s.CreateProject("boutique", "u", "main")
	other, _ := s.CreateProject("autre", "u", "main")
	waiting(t, s, p.ID, "<b>Export</b>", "backlog", "idle", "")
	waiting(t, s, p.ID, "Filtre", "specification", "validation", "")
	waiting(t, s, p.ID, "Panier", "developpement", "running", "developpeur")
	waiting(t, s, p.ID, "Login", "developpement", "question", "developpeur")
	waiting(t, s, p.ID, "Sombre", "revue", "failed", "relecteur")
	waiting(t, s, p.ID, "Recherche", "recette", "validation", "")
	waiting(t, s, p.ID, "Lien", "integration", "idle", "")
	pause := waiting(t, s, p.ID, "Pause", "backlog", "idle", "")
	s.UpdateTicket(pause.ID, func(x *store.Ticket) { x.Paused = true })
	annule := waiting(t, s, p.ID, "Annulé", "revue", "idle", "relecteur")
	s.UpdateTicket(annule.ID, func(x *store.Ticket) { x.Archived = true })
	waiting(t, s, other.ID, "Ailleurs", "revue", "idle", "relecteur")

	rec := do(h, "GET", "/projets/1", nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	body := main(t, rec.Body.String())
	for _, title := range []string{"Backlog", "Spécification", "Développement", "Revue", "Recette", "Intégration", "Terminé"} {
		if !strings.Contains(body, ">"+title+"<") {
			t.Errorf("colonne %q absente", title)
		}
	}
	for step, wants := range map[string][]string{
		"backlog":       {"&lt;b&gt;Export&lt;/b&gt;", "Pause", "en pause"},
		"specification": {"Filtre", "⏸ spec à valider"},
		"developpement": {"Panier", "● Développeur", "Login", "? question"},
		"revue":         {"Sombre", "✕ arrêté"},
		"recette":       {"Recherche", "⏸ recette à valider"},
		"integration":   {"Lien"},
		"termine":       {},
	} {
		col := column(t, body, step)
		for _, want := range wants {
			if !strings.Contains(col, want) {
				t.Errorf("colonne %s : %q absent", step, want)
			}
		}
	}
	if strings.Contains(body, "<b>Export</b>") || strings.Contains(body, "Annulé") || strings.Contains(body, "Ailleurs") {
		t.Fatal("titre non échappé, ticket annulé ou ticket d'un autre projet affiché")
	}
	if !strings.Contains(column(t, body, "backlog"), `href="/tickets/1"`) {
		t.Fatal("la carte ne mène pas à la fiche")
	}
	// Quota atteint : les tickets qui attendent leur tour le disent.
	until := time.Now().Add(time.Hour)
	s.SetExhaustedUntil(1, until.Unix())
	body = main(t, do(h, "GET", "/projets/1", nil).Body.String())
	if col := column(t, body, "backlog"); !strings.Contains(col, "⏳ quota, reprise "+until.Format("15:04")) {
		t.Fatal(col)
	}
	if col := column(t, body, "integration"); strings.Contains(col, "quota") {
		t.Fatal("un ticket qui n'attend aucun agent n'est pas en pause de quota")
	}
	for _, path := range []string{"/projets/999", "/projets/abc"} {
		if rec := do(h, "GET", path, nil); rec.Code != 404 {
			t.Errorf("%s : %d", path, rec.Code)
		}
	}
}

func TestKanbanForms(t *testing.T) {
	h, s, fe, _ := app(t)
	s.CreateProject("boutique", "u", "main")
	body := main(t, do(h, "GET", "/projets/1", nil).Body.String())
	for _, want := range []string{`action="/projets/1/tickets"`, "Nouveau ticket", `action="/projets/1/autonome"`, "Autonome par défaut"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
	rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"Total faux"}, "description": {"d"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/tickets/1" || !slices.Contains(fe.got(), "Wake") {
		t.Fatal(rec.Code, rec.Header().Get("Location"), fe.got())
	}
	// Une saisie refusée réaffiche le Kanban avec le motif, sans perdre ce qui était écrit.
	rec = do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"  "}, "description": {"ma longue description"}})
	if rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	page := rec.Body.String()
	if !strings.Contains(page, "Le titre du ticket est obligatoire") || !strings.Contains(page, `data-step="backlog"`) || !strings.Contains(page, "ma longue description") {
		t.Fatal(page)
	}
	if rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {strings.Repeat("é", 201)}}); rec.Code != 422 || !strings.Contains(rec.Body.String(), "200 caractères") {
		t.Fatal("titre trop long accepté :", rec.Code)
	}
	if rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {strings.Repeat("é", 200)}}); rec.Code != 303 {
		t.Fatal("titre de 200 caractères refusé :", rec.Code)
	}
	if rec := do(h, "POST", "/projets/999/tickets", url.Values{"kind": {"bug"}, "title": {"t"}}); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
	// Mode autonome par défaut : l'interrupteur propose l'inverse de l'état courant.
	if !strings.Contains(body, `name="on" value="1"`) {
		t.Fatal("interrupteur : activation attendue")
	}
	s.SetProjectAutonomous(1, true)
	if b := main(t, do(h, "GET", "/projets/1", nil).Body.String()); !strings.Contains(b, `name="on" value="0"`) {
		t.Fatal("interrupteur : désactivation attendue")
	}
}

func TestKanbanLaunchSheet(t *testing.T) {
	h, s, fe, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	if b := main(t, do(h, "GET", "/projets/1", nil).Body.String()); !strings.Contains(b, "Fiche de lancement") || !strings.Contains(b, "pas encore écrite") {
		t.Fatal("état de la fiche absent")
	}
	s.ClaimLaunch(p.ID)
	if b := main(t, do(h, "GET", "/projets/1", nil).Body.String()); !strings.Contains(b, "en cours d") {
		t.Fatal("écriture en cours non signalée")
	}
	s.SetLaunch(p.ID, "done", "## Démarrer\n\n`make run`\n\n<script>alert(1)</script>", "")
	b := main(t, do(h, "GET", "/projets/1", nil).Body.String())
	if !strings.Contains(b, `id="fiche-lancement"`) || !strings.Contains(b, "<h2>Démarrer</h2>") || strings.Contains(b, "<script>alert") ||
		!strings.Contains(b, `action="/projets/1/fiche"`) || !strings.Contains(b, "Refaire la fiche") {
		t.Fatal(b)
	}
	s.SetLaunch(p.ID, "failed", "", "délai dépassé")
	if b := main(t, do(h, "GET", "/projets/1", nil).Body.String()); !strings.Contains(b, "délai dépassé") {
		t.Fatal("échec non affiché")
	}
	rec := do(h, "POST", "/projets/1/fiche", nil)
	if rec.Code != 303 || !slices.Contains(fe.got(), "RedoLaunchSheet 1") {
		t.Fatal(rec.Code, fe.got())
	}
}

func testApp(t *testing.T) (http.Handler, *store.Store, *[]string) {
	t.Helper()
	data := t.TempDir()
	s, err := store.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var cloned []string
	clone := func(_ context.Context, url, dir string) (string, error) {
		cloned = append(cloned, url)
		return "main", os.MkdirAll(dir, 0o755)
	}
	mirror := func(_ context.Context, src, dst string) error {
		cloned = append(cloned, "miroir "+src+" -> "+dst)
		return os.MkdirAll(dst, 0o755)
	}
	return web.New(web.Deps{Store: s, Engine: &fakeEngine{data: data}, DataDir: data, Clone: clone, Mirror: mirror, Test: true}), s, &cloned
}

// Revue finale : l'instance de test travaille sur un miroir dans ses données, jamais sur le dépôt donné.
func TestTestModeMirrorsLocalRepo(t *testing.T) {
	h, s, cloned := testApp(t)
	if rec := do(h, "POST", "/projets", url.Values{"name": {"demo"}, "remote_url": {"/tmp/depot.git"}}); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
	p, _ := s.Project(1)
	if !strings.HasSuffix(p.RemoteURL, "/mirrors/demo.git") || len(*cloned) != 2 ||
		(*cloned)[0] != "miroir /tmp/depot.git -> "+p.RemoteURL || (*cloned)[1] != p.RemoteURL {
		t.Fatalf("%q %q", p.RemoteURL, *cloned)
	}
}

// Review Focus 4 : l'instance de test ne touche à aucun dépôt GitHub.
func TestTestModeRefusesGitHub(t *testing.T) {
	h, _, cloned := testApp(t)
	for _, u := range []string{"git@github.com:a/b.git", "https://github.com/a/b", "ssh://git@exemple.org/b.git"} {
		rec := do(h, "POST", "/projets", url.Values{"name": {"demo"}, "remote_url": {u}})
		if rec.Code != 422 || !strings.Contains(html.UnescapeString(rec.Body.String()), "L'instance de test n'accepte que des dépôts locaux") {
			t.Errorf("%s : %d", u, rec.Code)
		}
	}
	if len(*cloned) != 0 {
		t.Fatal("clone tenté :", *cloned)
	}
	if rec := do(h, "POST", "/projets", url.Values{"name": {"demo"}, "remote_url": {"/tmp/depot.git"}}); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
}

func TestTestBanner(t *testing.T) {
	h, _, _ := testApp(t)
	if b := do(h, "GET", "/projets", nil).Body.String(); !strings.Contains(b, "Instance de test") {
		t.Fatal("bandeau absent")
	}
	h2, _, _, _ := app(t)
	if b := do(h2, "GET", "/projets", nil).Body.String(); strings.Contains(b, "Instance de test") {
		t.Fatal("bandeau sur l'instance réelle")
	}
}
