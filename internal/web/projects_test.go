package web_test

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/store/storetest"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	if !strings.Contains(column(t, body, "backlog"), `href="/tickets/1?de=kanban"`) {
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
	t.Parallel()
	h, s, fe, _ := app(t)
	s.CreateProject("boutique", "u", "main")
	body := main(t, do(h, "GET", "/projets/1", nil).Body.String())
	for _, want := range []string{`action="/projets/1/tickets"`, "Nouveau ticket", `action="/projets/1/autonome"`, "Autonome par défaut"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
	rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"Total faux"}, "description": {"d"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/projets/1?fait=creer&ticket=1" || !slices.Contains(fe.got(), "Wake") {
		t.Fatal(rec.Code, rec.Header().Get("Location"), fe.got())
	}
	// Une saisie refusée réaffiche le Kanban avec le motif, sans perdre ce qui était écrit.
	rec = do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"  "}, "description": {"ma longue description"}})
	if rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	page := rec.Body.String()
	if strings.Contains(page, `class="toast"`) {
		t.Fatal("une création refusée montre une confirmation")
	}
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
	t.Parallel()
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
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	h, _, _ := testApp(t)
	if b := do(h, "GET", "/projets", nil).Body.String(); !strings.Contains(b, "Instance de test") {
		t.Fatal("bandeau absent")
	}
	h2, _, _, _ := app(t)
	if b := do(h2, "GET", "/projets", nil).Body.String(); strings.Contains(b, "Instance de test") {
		t.Fatal("bandeau sur l'instance réelle")
	}
}

// finished crée un ticket terminé, avec sa date de fusion (0 = inconnue) et celle de sa dernière PR.
func finished(t *testing.T, s *store.Store, projectID int64, title string, mergedAt, ciSince int64) store.Ticket {
	t.Helper()
	tk := waiting(t, s, projectID, title, "termine", "idle", "")
	tk, err := s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.MergedAt, x.CISince = mergedAt, ciSince })
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// colonne rend la seule section d'une colonne du Kanban du projet, les numéros de ses cartes dans l'ordre et son compteur.
func colonne(t *testing.T, h http.Handler, projectID int64, step string) (string, []int64, string) {
	t.Helper()
	rec := do(h, "GET", fmt.Sprintf("/projets/%d", projectID), nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	col := column(t, main(t, rec.Body.String()), step)
	col, _, ok := strings.Cut(col, "</section>")
	if !ok {
		t.Fatal("colonne non fermée")
	}
	var ids []int64
	for _, m := range regexp.MustCompile(`href="/tickets/(\d+)\?de=kanban"`).FindAllStringSubmatch(col, -1) {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		ids = append(ids, id)
	}
	count := ""
	if m := regexp.MustCompile(`class="count">(\d+)<`).FindStringSubmatch(col); m != nil {
		count = m[1]
	}
	return col, ids, count
}

func wantColumn(t *testing.T, h http.Handler, projectID int64, step string, count int, ids ...int64) {
	t.Helper()
	_, got, n := colonne(t, h, projectID, step)
	if !slices.Equal(got, ids) || n != strconv.Itoa(count) {
		t.Fatalf("colonne %s : cartes %v (voulu %v), compteur %s (voulu %d)", step, got, ids, n, count)
	}
}

func TestKanbanDoneShowsTheTenLastMerged(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	// 15 tickets fusionnés dans un ordre sans rapport avec leur numéro : le ticket n est fusionné au rang (n*7)%15.
	order := make([]int64, 15) // du plus récemment fusionné au plus ancien
	for n := int64(1); n <= 15; n++ {
		rank := n * 7 % 15
		finished(t, s, p.ID, fmt.Sprintf("T%02d", n), 1000+rank, 0)
		order[14-rank] = n
	}
	wantColumn(t, h, p.ID, "termine", 15, order[:10]...)
}

func TestKanbanDoneEleventhMerge(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	late := waiting(t, s, p.ID, "Tardif", "integration", "idle", "")
	for n := int64(1); n <= 10; n++ {
		finished(t, s, p.ID, "t", 1000+n, 0)
	}
	wantColumn(t, h, p.ID, "termine", 10, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2)
	s.UpdateTicket(late.ID, func(x *store.Ticket) { x.Step, x.MergedAt = "termine", 2000 })
	wantColumn(t, h, p.ID, "termine", 11, 1, 11, 10, 9, 8, 7, 6, 5, 4, 3)
}

func TestKanbanDoneUpToTenAllShown(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	for n := int64(1); n <= 9; n++ {
		finished(t, s, p.ID, "t", 1000+n, 0)
	}
	wantColumn(t, h, p.ID, "termine", 9, 9, 8, 7, 6, 5, 4, 3, 2, 1)
	finished(t, s, p.ID, "t", 1010, 0)
	wantColumn(t, h, p.ID, "termine", 10, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1)
}

// À date de fusion égale, le plus grand numéro passe devant, quelle que soit la date de la PR.
func TestKanbanDoneSameMergeDate(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	finished(t, s, p.ID, "a", 1000, 900)
	finished(t, s, p.ID, "b", 1000, 800)
	finished(t, s, p.ID, "c", 1000, 700)
	wantColumn(t, h, p.ID, "termine", 3, 3, 2, 1)
}

// Les tickets terminés avant l'enregistrement des dates viennent après, par dernière PR puis par numéro.
func TestKanbanDoneUnknownMergeDates(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	finished(t, s, p.ID, "sans rien", 0, 0)
	finished(t, s, p.ID, "PR récente", 0, 9000)
	finished(t, s, p.ID, "fusion ancienne", 100, 0)
	finished(t, s, p.ID, "PR ancienne", 0, 500)
	finished(t, s, p.ID, "PR récente aussi", 0, 9000)
	finished(t, s, p.ID, "sans rien non plus", 0, 0)
	finished(t, s, p.ID, "fusion récente", 200, 0)
	wantColumn(t, h, p.ID, "termine", 7, 7, 3, 5, 2, 4, 6, 1)
}

func TestKanbanDoneHiddenTickets(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	for n := int64(1); n <= 12; n++ {
		finished(t, s, p.ID, fmt.Sprintf("Ticket-%02d", n), 1000+n, 0)
	}
	cancelled := finished(t, s, p.ID, "Annulé", 5000, 0)
	s.UpdateTicket(cancelled.ID, func(x *store.Ticket) { x.Archived = true })
	shown := []int64{12, 11, 10, 9, 8, 7, 6, 5, 4, 3}
	wantColumn(t, h, p.ID, "termine", 12, shown...)

	// « Passer en premier » sur un ticket masqué ne le fait pas revenir.
	if err := s.MoveFirst(1); err != nil {
		t.Fatal(err)
	}
	wantColumn(t, h, p.ID, "termine", 12, shown...)

	// Besides its title, counter and cards, the column only holds the link to the list of finished tickets.
	col, _, _ := colonne(t, h, p.ID, "termine")
	rest := regexp.MustCompile(`(?s)<h2>.*?</h2>|<a class="card".*?</a>`).ReplaceAllString(col, "")
	link := fmt.Sprintf(`<a class="all" href="/projets/%d/termines">Voir les 12 terminés →</a>`, p.ID)
	if _, after, _ := strings.Cut(rest, ">"); strings.TrimSpace(after) != link {
		t.Fatalf("contenu en trop dans la colonne : %q", after)
	}

	// La fiche et le journal d'un ticket masqué restent accessibles.
	for _, path := range []string{"/tickets/1", "/tickets/1/journal"} {
		rec := do(h, "GET", path, nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Ticket-01") {
			t.Fatal(path, rec.Code)
		}
	}
}

func TestKanbanDonePerProject(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	a, _ := s.CreateProject("boutique", "u", "main")
	b, _ := s.CreateProject("vitrine", "u", "main")
	for n := int64(1); n <= 11; n++ {
		finished(t, s, a.ID, "a", 1000+n, 0) // numéros impairs
		finished(t, s, b.ID, "b", 2000+n, 0) // numéros pairs
	}
	wantColumn(t, h, a.ID, "termine", 11, 21, 19, 17, 15, 13, 11, 9, 7, 5, 3)
	wantColumn(t, h, b.ID, "termine", 11, 22, 20, 18, 16, 14, 12, 10, 8, 6, 4)
}

// La limite ne touche que « Terminé » : les autres colonnes gardent toutes leurs cartes, dans l'ordre choisi.
func TestKanbanOtherColumnsAreNotLimited(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("newton", "u", "main")
	s.SetNewton(p.ID, true)
	var backlog, proposals []int64
	for n := 0; n < 12; n++ {
		backlog = append(backlog, waiting(t, s, p.ID, "b", "backlog", "idle", "").ID)
	}
	for n := 0; n < 12; n++ {
		tk, err := s.CreateProposal(p.ID, "feature", "p", "d", store.Origin{Audit: "1", Pass: "Usage"})
		if err != nil {
			t.Fatal(err)
		}
		proposals = append(proposals, tk.ID)
	}
	s.MoveFirst(backlog[11])
	backlog = append([]int64{backlog[11]}, backlog[:11]...)
	wantColumn(t, h, p.ID, "backlog", 12, backlog...)
	wantColumn(t, h, p.ID, "propositions", 12, proposals...)
}

// donePage returns the content of the list of finished tickets of a project and the ticket numbers of its rows.
func donePage(t *testing.T, h http.Handler, projectID int64) (string, []int64) {
	t.Helper()
	rec := do(h, "GET", fmt.Sprintf("/projets/%d/termines", projectID), nil)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	body := main(t, rec.Body.String())
	var ids []int64
	for _, m := range regexp.MustCompile(`href="/tickets/(\d+)"`).FindAllStringSubmatch(body, -1) {
		id, _ := strconv.ParseInt(m[1], 10, 64)
		ids = append(ids, id)
	}
	return body, ids
}

func TestDoneListShowsEveryFinishedTicket(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	bug, err := s.CreateTicket(p.ID, "bug", "Ticket-01", "d")
	if err != nil {
		t.Fatal(err)
	}
	s.UpdateTicket(bug.ID, func(x *store.Ticket) {
		x.Step, x.MergedAt, x.Prio = "termine", day.AddDate(0, 0, 1).Unix(), true
	})
	for n := 2; n <= 12; n++ {
		finished(t, s, p.ID, fmt.Sprintf("Ticket-%02d", n), day.AddDate(0, 0, n).Unix(), 0)
	}
	body, ids := donePage(t, h, p.ID)
	if !slices.Equal(ids, []int64{12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}) {
		t.Fatal(ids)
	}
	rows := strings.Split(body, "<tr")[2:]
	if len(rows) != 12 {
		t.Fatal(len(rows))
	}
	text := func(row string) string {
		row, _, _ = strings.Cut("<tr"+row, "</tr>")
		return strings.Join(strings.Fields(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(row, " ")), " ")
	}
	if got := text(rows[0]); got != "#12 feature Ticket-12 13/12/2026" {
		t.Fatal(got)
	}
	if got := text(rows[11]); got != "#1 bug PRIO Ticket-01 02/12/2026" {
		t.Fatal(got)
	}
	for _, want := range []string{
		`Tickets terminés <span class="muted total">· 12</span>`,
		fmt.Sprintf(`<a href="/projets/%d">boutique</a>`, p.ID),
		"Du plus récemment fusionné au plus ancien.",
	} {
		if !strings.Contains(body, want) {
			t.Fatal(want, body)
		}
	}
}

// The first ten rows are the ten cards of the column; only an unknown merge date is shown as such.
func TestDoneListOrderMatchesKanban(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	for _, d := range [][2]int64{{0, 0}, {0, 9000}, {100, 0}, {0, 500}, {0, 9000}, {0, 0}, {200, 0},
		{200, 0}, {300, 0}, {0, 700}, {400, 0}, {50, 0}} {
		finished(t, s, p.ID, "t", d[0], d[1])
	}
	body, ids := donePage(t, h, p.ID)
	if !slices.Equal(ids, []int64{11, 9, 8, 7, 3, 12, 5, 2, 10, 4, 6, 1}) {
		t.Fatal(ids)
	}
	wantColumn(t, h, p.ID, "termine", 12, ids[:10]...)
	if n := strings.Count(body, ">inconnue<"); n != 6 {
		t.Fatal(n, body)
	}
}

func TestDoneListHidesOtherTickets(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	other, _ := s.CreateProject("vitrine", "u", "main")
	done := finished(t, s, p.ID, "Fini", 1000, 0)
	cancelled := finished(t, s, p.ID, "Annulé", 2000, 0)
	s.UpdateTicket(cancelled.ID, func(x *store.Ticket) { x.Archived = true })
	for _, rejected := range []bool{false, true} {
		tk, err := s.CreateProposal(p.ID, "feature", "Proposition", "d", store.Origin{Audit: "1", Pass: "Usage"})
		if err != nil {
			t.Fatal(err)
		}
		if rejected {
			s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Archived = true })
		}
	}
	waiting(t, s, p.ID, "En cours", "integration", "idle", "")
	finished(t, s, other.ID, "Ailleurs", 3000, 0)
	if body, ids := donePage(t, h, p.ID); !slices.Equal(ids, []int64{done.ID}) {
		t.Fatal(ids, body)
	}
}

func TestDoneListEmptyAndUnknownProject(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	body, _ := donePage(t, h, p.ID)
	if !strings.Contains(body, "Aucun ticket terminé.") || strings.Contains(body, "<table") {
		t.Fatal(body)
	}
	for _, id := range []string{"999", "abc"} {
		if rec := do(h, "GET", "/projets/"+id+"/termines", nil); rec.Code != 404 {
			t.Fatal(id, rec.Code)
		}
	}
}

// Above ten finished tickets, a link under the last card gives the total and opens the list.
func TestKanbanDoneLinkAboveTen(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	link := fmt.Sprintf(`<a class="all" href="/projets/%d/termines">Voir les 11 terminés →</a>`, p.ID)
	for n := int64(1); n <= 11; n++ {
		finished(t, s, p.ID, "t", 1000+n, 0)
	}
	col, ids, count := colonne(t, h, p.ID, "termine")
	if len(ids) != 10 || count != "11" {
		t.Fatal(ids, count)
	}
	if i := strings.Index(col, link); i < 0 || i < strings.LastIndex(col, `<a class="card"`) {
		t.Fatal(col)
	}
}

func TestKanbanDoneNoLinkUpToTen(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	for n := 0; n < 12; n++ {
		waiting(t, s, p.ID, "b", "backlog", "idle", "")
	}
	check := func(finishedCount int) {
		t.Helper()
		body := do(h, "GET", fmt.Sprintf("/projets/%d", p.ID), nil).Body.String()
		if strings.Contains(body, "/termines") || strings.Contains(body, "Voir les") {
			t.Fatal(finishedCount, "lien en trop")
		}
	}
	check(0)
	for n := int64(1); n <= 10; n++ {
		finished(t, s, p.ID, "t", 1000+n, 0)
	}
	check(10)
}
