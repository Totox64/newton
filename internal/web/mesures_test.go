package web_test

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/web"
)

// mesApp est une instance avec un accès direct à sa base, pour poser des exécutions à des dates choisies.
func mesApp(t *testing.T) (http.Handler, *store.Store, *sql.DB) {
	t.Helper()
	data := t.TempDir()
	path := filepath.Join(data, "newton.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return web.New(web.Deps{Store: s, Engine: &fakeEngine{data: data}, DataDir: data}), s, db
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func getPage(h http.Handler, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.Host = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// mesData pose deux projets, deux abonnements, trois tickets (dont un annulé) et des exécutions récentes.
func mesData(t *testing.T) (http.Handler, *store.Store, *sql.DB) {
	h, s, db := mesApp(t)
	for _, q := range []string{
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('alpha','u','main','x'), ('beta','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('perso','tok-perso-0123456789','x'), ('pro','tok-pro-9876543210','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','Premier','d','x'), (1,'bug','Annulé un','d','x'), (2,'feature','Autre','d','x')`,
		`UPDATE tickets SET archived = 1 WHERE id = 2`,
	} {
		mustExec(t, db, q)
	}
	now := stamp(time.Now())
	run := func(ticket any, project, sub int, agent, model, status string) int64 {
		res, err := db.Exec(`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, duration_ms, input_tokens, output_tokens,
			cache_read_tokens, cache_creation_tokens, cost_usd, started_at) VALUES (?,?,?,?,?,?,125000,1000,200,300,400,0.75,?)`,
			ticket, project, sub, agent, model, status, now)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	dev := run(1, 1, 1, "developpeur", "opus", "done")
	run(2, 1, 1, "developpeur", "opus", "failed")
	run(3, 2, 2, "relecteur", "sonnet", "done")
	run(nil, 1, 1, "eclaireur", "sonnet", "running")
	mustExec(t, db, `INSERT INTO command_measures (run_id, ticket_id, project_id, command, started_at, duration_ms, peak_bytes, cpu_ms, wait_ms, weight)
		VALUES (?,1,1,'x',?,1,2147483648,60000,5000,3), (?,1,1,'y',?,1,NULL,NULL,NULL,NULL)`, dev, now, dev, now)
	return h, s, db
}

func TestMesuresTabInBar(t *testing.T) {
	h, _, _ := mesData(t)
	tab := regexp.MustCompile(`<a class="tab[^"]*" href="/projets">Projets</a>\s*<a class="tab( on)?" href="/mesures">Mesures</a>`)
	for _, p := range []string{"/a-traiter", "/projets", "/reglages", "/mesures", "/mesures/technique", "/mesures/usage"} {
		rec := getPage(h, p)
		if rec.Code != 200 {
			t.Fatal(p, rec.Code)
		}
		m := tab.FindStringSubmatch(rec.Body.String())
		if m == nil {
			t.Fatalf("%s : onglet absent", p)
		}
		if on := strings.HasPrefix(p, "/mesures"); (m[1] != "") != on {
			t.Fatalf("%s : actif = %q", p, m[1])
		}
	}
}

func TestHomeRuleUnchanged(t *testing.T) {
	h, _, _ := mesApp(t)
	if rec := getPage(h, "/"); rec.Code != 302 || rec.Header().Get("Location") != "/projets" {
		t.Fatal(rec.Code, rec.Header().Get("Location"))
	}
}

func TestMesuresDefaultsAndParams(t *testing.T) {
	h, _, _ := mesData(t)
	body := getPage(h, "/mesures").Body.String()
	if !strings.Contains(body, `class="on" href="/mesures?axe=projet&amp;periode=7j"`) && !strings.Contains(body, `href="/mesures?axe=projet&amp;periode=7j" class="on"`) {
		t.Fatal("axe projet et 7 jours attendus par défaut")
	}
	body = getPage(h, "/mesures?axe=agent&periode=30j").Body.String()
	for _, want := range []string{`on" href="/mesures?axe=agent&amp;periode=30j"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("lien actif absent : %s", want)
		}
	}
	if !strings.Contains(body, `href="/mesures?axe=agent&amp;periode=7j"`) || !strings.Contains(body, `href="/mesures?axe=modele&amp;periode=30j"`) {
		t.Fatal("liens d'axe et de période manquants")
	}
	for _, bad := range []string{"/mesures?axe=zzz&periode=1000j", "/mesures?axe='%20OR%201=1&periode=", "/mesures?axe=agent&valeur=x&page=-3", "/mesures?page=abc"} {
		if rec := getPage(h, bad); rec.Code != 200 {
			t.Fatal(bad, rec.Code)
		}
	}
	if body := getPage(h, "/mesures?axe=zzz").Body.String(); !strings.Contains(body, `on" href="/mesures?axe=projet&amp;periode=7j"`) {
		t.Fatal("axe hors liste : défaut attendu")
	}
}

func TestMesuresSynthesis(t *testing.T) {
	h, _, _ := mesData(t)
	body := getPage(h, "/mesures?axe=agent").Body.String()
	for _, want := range []string{"Développeur", "Relecteur", "Éclaireur", "Total", "<tfoot>"} {
		if !strings.Contains(body, want) {
			t.Fatalf("%q absent", want)
		}
	}
	if strings.Contains(body, ">developpeur<") || strings.Contains(body, ">eclaireur<") {
		t.Fatal("nom technique montré")
	}
	// Un développeur : 2 exécutions ; l'une d'elles a des commandes à moitié connues (◐), l'Éclaireur n'en a aucune (inconnu).
	if !strings.Contains(body, "◐") || !strings.Contains(body, `<span class="unk">inconnu</span>`) {
		t.Fatal("◐ et inconnu attendus")
	}
	if !strings.Contains(body, "4 min") {
		t.Fatal("durée longue attendue")
	}
	byProj := getPage(h, "/mesures?axe=projet").Body.String()
	for _, want := range []string{">alpha</a>", ">beta</a>"} {
		if !strings.Contains(byProj, want) {
			t.Fatalf("%q absent", want)
		}
	}
	bySub := getPage(h, "/mesures?axe=abonnement").Body.String()
	if !strings.Contains(bySub, ">perso</a>") || !strings.Contains(bySub, ">pro</a>") {
		t.Fatal("abonnements par leur nom")
	}
	if strings.Contains(byProj, "<form") || strings.Contains(body, "<form") {
		t.Fatal("aucun formulaire attendu")
	}
}

func TestMesuresReturnsNote(t *testing.T) {
	h, _, _ := mesData(t)
	for axe, want := range map[string]bool{"projet": false, "agent": true, "modele": true, "abonnement": true} {
		body := getPage(h, "/mesures?axe="+axe).Body.String()
		if got := strings.Contains(body, "rattachés à une exécution"); got != want {
			t.Fatalf("%s : note = %v", axe, got)
		}
	}
}

func TestMesuresDetailAndLinks(t *testing.T) {
	h, _, db := mesData(t)
	body := getPage(h, "/mesures?axe=agent&valeur=developpeur").Body.String()
	if !strings.Contains(body, `href="/tickets/1"`) {
		t.Fatal("lien vers le ticket")
	}
	if strings.Contains(body, `href="/tickets/2"`) || !strings.Contains(body, "Annulé un") || !strings.Contains(body, "annulé") {
		t.Fatal("un ticket annulé n'a pas de lien mais garde son titre et la mention")
	}
	if !strings.Contains(body, "Développeur") {
		t.Fatal("titre lisible")
	}
	scout := getPage(h, "/mesures?axe=agent&valeur=eclaireur").Body.String()
	if !strings.Contains(scout, `href="/projets/1"`) || strings.Contains(scout, `href="/tickets/0"`) {
		t.Fatal("l'Éclaireur renvoie à son projet")
	}
	// Pagination.
	now := stamp(time.Now())
	for i := 0; i < 120; i++ {
		mustExec(t, db, `INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at) VALUES (1,1,1,'testeur','opus','done',?)`, now)
	}
	p1 := getPage(h, "/mesures?axe=agent&valeur=testeur").Body.String()
	if !strings.Contains(p1, "Page 1 sur 3") || !strings.Contains(p1, "Suivante") || strings.Contains(p1, `href="/mesures?axe=agent&amp;page=0`) {
		t.Fatal("page 1")
	}
	if strings.Contains(p1, "<a href=\"/mesures?axe=agent&amp;periode=7j&amp;valeur=testeur&amp;page=0\"") {
		t.Fatal("précédente sur la première page")
	}
	p3 := getPage(h, "/mesures?axe=agent&valeur=testeur&page=3").Body.String()
	if !strings.Contains(p3, "Page 3 sur 3") || !strings.Contains(p3, "Précédente") {
		t.Fatal("page 3")
	}
	if strings.Count(p1, "<tr>") < 51 && strings.Count(p1, "<tr") < 51 {
		t.Fatal("50 lignes attendues")
	}
}

func TestMesuresEmptyStates(t *testing.T) {
	h, _, db := mesApp(t)
	for _, p := range []string{"/mesures", "/mesures/technique", "/mesures/usage"} {
		body := getPage(h, p).Body.String()
		if !strings.Contains(body, "Rien à montrer") || strings.Contains(body, "<table") || strings.Contains(body, "<tfoot") {
			t.Fatalf("%s : instance neuve : %s", p, body)
		}
	}
	// Des données, mais anciennes : la période dit qu'il n'y a rien et laisse en changer.
	mustExec(t, db, `INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	mustExec(t, db, `INSERT INTO subscriptions (name, token, created_at) VALUES ('s','t','x')`)
	mustExec(t, db, `INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at) VALUES (NULL,1,1,'eclaireur','m','done','2020-01-01T00:00:00Z')`)
	body := getPage(h, "/mesures?periode=jour").Body.String()
	if strings.Contains(body, "<table") || !strings.Contains(body, "Aucune exécution") || !strings.Contains(body, `href="/mesures?axe=projet&amp;periode=tout"`) {
		t.Fatal("période sans donnée")
	}
	if body := getPage(h, "/mesures?periode=tout").Body.String(); !strings.Contains(body, "<table") {
		t.Fatal("tout l'historique")
	}
	for _, fam := range []string{"/mesures?axe=agent&valeur=eclaireur&periode=jour"} {
		if body := getPage(h, fam).Body.String(); strings.Contains(body, "<table") || !strings.Contains(body, "Aucune exécution") {
			t.Fatal("détail sans donnée")
		}
	}
	_ = fmt.Sprint
}
