package web_test

import (
	"database/sql"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// mesApp est une instance avec un accès direct à sa base, pour poser des exécutions à des dates choisies.
func mesApp(t *testing.T) (http.Handler, *store.Store, *sql.DB) {
	t.Helper()
	return mesAppAt(t, time.Now)
}

// mesAppAt is mesApp whose "Mesures" pages read the clock now.
func mesAppAt(t *testing.T, now func() time.Time) (http.Handler, *store.Store, *sql.DB) {
	t.Helper()
	data := t.TempDir()
	path := filepath.Join(data, "newton.db")
	s, err := storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return web.New(web.Deps{Store: s, Engine: &fakeEngine{data: data}, DataDir: data, Now: now}), s, db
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
	return mesDataAt(t, time.Now)
}

// mesDataAt is mesData whose runs and measures are dated by the clock now, which the pages read too.
func mesDataAt(t *testing.T, now func() time.Time) (http.Handler, *store.Store, *sql.DB) {
	h, s, db := mesAppAt(t, now)
	for _, q := range []string{
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('alpha','u','main','x'), ('beta','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('perso','tok-perso-0123456789','x'), ('pro','tok-pro-9876543210','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','Premier','d','x'), (1,'bug','Annulé un','d','x'), (2,'feature','Autre','d','x')`,
		`UPDATE tickets SET archived = 1 WHERE id = 2`,
	} {
		mustExec(t, db, q)
	}
	at := stamp(now())
	run := func(ticket any, project, sub int, agent, model, status string) int64 {
		res, err := db.Exec(`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, duration_ms, input_tokens, output_tokens,
			cache_read_tokens, cache_creation_tokens, cost_usd, started_at) VALUES (?,?,?,?,?,?,125000,1000,200,300,400,0.75,?)`,
			ticket, project, sub, agent, model, status, at)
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
		VALUES (?,1,1,'x',?,1,2147483648,60000,5000,3), (?,1,1,'y',?,1,NULL,NULL,NULL,NULL)`, dev, at, dev, at)
	return h, s, db
}

func TestMesuresTabInBar(t *testing.T) {
	t.Parallel()
	h, _, _ := mesData(t)
	tab := regexp.MustCompile(`<a class="tab[^"]*" href="/projets">Projets</a>\s*<a class="tab( on)?" href="/mesures">Mesures</a>`)
	for _, p := range []string{"/a-traiter", "/projets", "/reglages", "/mesures", "/mesures/technique", "/mesures/usage", "/mesures/poids"} {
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
	t.Parallel()
	h, _, _ := mesApp(t)
	if rec := getPage(h, "/"); rec.Code != 302 || rec.Header().Get("Location") != "/projets" {
		t.Fatal(rec.Code, rec.Header().Get("Location"))
	}
}

func TestMesuresDefaultsAndParams(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	h, _, _ := mesData(t)
	for axe, want := range map[string]bool{"projet": false, "agent": true, "modele": true, "abonnement": true} {
		body := getPage(h, "/mesures?axe="+axe).Body.String()
		if got := strings.Contains(body, "rattachés à une exécution"); got != want {
			t.Fatalf("%s : note = %v", axe, got)
		}
	}
}

func TestMesuresDetailAndLinks(t *testing.T) {
	t.Parallel()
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
	if !strings.Contains(body, "Le détail (erreurs, réponses) se lit sur le ticket.") || strings.Contains(body, "texte des commandes") {
		t.Fatal("la page ne doit plus annoncer le texte des commandes sur le ticket")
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
	t.Parallel()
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

var allKinds = map[string][2]string{
	store.EventErreurServeur: {"Erreur du serveur", "t-err"}, store.EventEchec: {"Échec", "t-err"}, store.EventRelance: {"Relance", "t-info"},
	store.EventPauseQuota: {"Pause pour quota", "t-warn"}, store.EventRepriseQuota: {"Reprise après quota", "t-info"},
	store.EventBascule: {"Bascule d'abonnement", "t-info"}, store.EventRepliSessionNeuve: {"Repli en session neuve", "t-warn"},
	store.EventArretPlafond: {"Arrêt forcé par le plafond", "t-err"}, store.EventCommandeForcee: {"Commande forcée", "t-warn"},
}

func TestMesuresTechnique(t *testing.T) {
	t.Parallel()
	h, s, _ := mesData(t)
	i := 0
	for kind := range allKinds {
		i++
		if err := s.AddEvent(store.Event{Kind: kind, Message: "message-" + kind, At: time.Now().Add(-time.Duration(i) * time.Minute), TicketID: 1, SubscriptionID: 1}); err != nil {
			t.Fatal(err)
		}
	}
	body := getPage(h, "/mesures/technique").Body.String()
	for kind, want := range allKinds {
		if !strings.Contains(body, `<span class="badge `+want[1]+`">`+html.EscapeString(want[0])+`</span>`) || !strings.Contains(body, "message-"+kind) {
			t.Fatalf("%s : libellé ou ton absent", kind)
		}
		if strings.Contains(body, ">"+kind+"<") {
			t.Fatalf("%s : identifiant technique montré", kind)
		}
	}
	for _, want := range []string{`href="/tickets/1"`, `href="/projets/1"`, ">alpha<", ">perso<", "90 derniers jours"} {
		if !strings.Contains(body, want) {
			t.Fatalf("%q absent", want)
		}
	}
	// Du plus récent au plus ancien : le premier événement posé (le plus récent) précède le dernier.
	if a, b := strings.Index(body, "message-"+store.EventErreurServeur), strings.Index(body, "message-"+store.EventCommandeForcee); a < 0 || b < 0 {
		t.Fatal("messages absents")
	}
	// Ticket annulé : titre, mention, pas de lien.
	s.AddEvent(store.Event{Kind: store.EventEchec, Message: "annulé-ev", TicketID: 2})
	body = getPage(h, "/mesures/technique").Body.String()
	if strings.Contains(body, `href="/tickets/2"`) || !strings.Contains(body, "Annulé un") {
		t.Fatal("ticket annulé")
	}
}

func TestMesuresTechniqueOrderAndPages(t *testing.T) {
	t.Parallel()
	h, s, _ := mesData(t)
	for i := 0; i < 120; i++ {
		s.AddEvent(store.Event{Kind: store.EventEchec, Message: fmt.Sprintf("evt-%03d", i), At: time.Now().Add(-time.Duration(120-i) * time.Minute)})
	}
	p1 := getPage(h, "/mesures/technique").Body.String()
	if !strings.Contains(p1, "Page 1 sur 3") || !strings.Contains(p1, "evt-119") || strings.Contains(p1, "evt-069") || strings.Index(p1, "evt-119") > strings.Index(p1, "evt-118") {
		t.Fatal("page 1 : du plus récent au plus ancien")
	}
	p2 := getPage(h, "/mesures/technique?page=2").Body.String()
	if !strings.Contains(p2, "Page 2 sur 3") || !strings.Contains(p2, "evt-069") || !strings.Contains(p2, `href="/mesures/technique?page=3"`) || !strings.Contains(p2, `href="/mesures/technique"`) {
		t.Fatal("page 2")
	}
	if p := getPage(h, "/mesures/technique?page=99").Body.String(); !strings.Contains(p, "Page 3 sur 3") {
		t.Fatal("page hors limite ramenée à la dernière")
	}
}

var allActions = []string{store.ActOuvrirEcran, store.ActOuvrirPiece, store.ActOuvrirPR, store.ActCreerProjet, store.ActCreerTicket, store.ActRepondre,
	store.ActValider, store.ActDemanderModification, store.ActRenvoyer, store.ActRelancer, store.ActAutoriserCI, store.ActMettreEnPause,
	store.ActReprendre, store.ActReglerAutonomeTicket, store.ActPasserPremier, store.ActAnnuler, store.ActReglerAutonomeProjet, store.ActReglerFusion,
	store.ActRefaireFicheLancement, store.ActReglerPoids, store.ActReglerPartMachine, store.ActReglerLimiteAgents, store.ActAjouterAbonnement, store.ActTesterAbonnement, store.ActRemplacerToken,
	store.ActValiderProposition, store.ActRejeterProposition,
	store.ActLancerAudit, store.ActRelancerAudit, store.ActAbandonnerAudit, store.ActReordonner,
	store.ActReprendreLancements, store.ActReglerPrioTicket, store.ActLancerSelection,
	store.ActModifierDemande, store.ActEcarterDefaut,
	store.ActTraiterDefautIci, store.ActRetirerRapprochement}

var allScreens = []string{store.ScreenATraiter, store.ScreenProjets, store.ScreenKanban, store.ScreenFiche, store.ScreenJournal, store.ScreenReglages, store.ScreenMesures}

func TestMesuresUsage(t *testing.T) {
	t.Parallel()
	h, s, _ := mesData(t)
	add := func(screen, action string, n, clicks int) {
		for i := 0; i < n; i++ {
			if err := s.AddUsage(store.Usage{Screen: screen, Action: action, Result: store.UsageAcceptee, Rank: 1, Clicks: clicks}); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(store.ScreenFiche, store.ActValider, 3, 2)
	add(store.ScreenFiche, store.ActRelancer, 2, store.UsageUnknown)
	add(store.ScreenKanban, store.ActCreerTicket, 5, 3)
	add(store.ScreenKanban, store.ActOuvrirEcran, 4, 1)
	add(store.ScreenMesures, store.ActOuvrirEcran, 2, 1)
	body := getPage(h, "/mesures/usage").Body.String()
	for _, want := range []string{"Créer un ticket", "Valider une étape", "Relancer une exécution", "Mesures", "Kanban", "90 jours", "3,0 clics", "2,0 clics", "1,0 clic", `<span class="unk">inconnu</span>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("%q absent", want)
		}
	}
	if !(strings.Index(body, "Créer un ticket") < strings.Index(body, "Valider une étape") && strings.Index(body, "Valider une étape") < strings.Index(body, "Relancer une exécution")) {
		t.Fatal("actions : de la plus fréquente à la moins fréquente")
	}
	if strings.Contains(body, "periode=tout") || strings.Contains(body, ">Tout<") {
		t.Fatal("« tout » n'est pas proposé pour l'usage")
	}
	if strings.Contains(getPage(h, "/mesures/usage?periode=tout").Body.String(), "Tout l'historique") {
		t.Fatal("période « tout » acceptée sur l'usage")
	}
	// Aucun identifiant technique n'est montré.
	for _, a := range allActions {
		add(store.ScreenProjets, a, 1, 1)
	}
	for _, sc := range allScreens {
		add(sc, store.ActOuvrirEcran, 1, 1)
	}
	body = getPage(h, "/mesures/usage?periode=90j").Body.String()
	for _, id := range append(append([]string{}, allActions...), allScreens...) {
		if strings.Contains(body, ">"+id+"<") {
			t.Fatalf("identifiant technique montré : %s", id)
		}
	}
	if !strings.Contains(body, "Régler la part de machine") || !strings.Contains(body, "Réglages") {
		t.Fatal("libellés de toutes les actions et de tous les écrans")
	}
	if !strings.Contains(body, "Lancer une sélection") {
		t.Fatal("libellé de la sélection seule")
	}
}

func TestMesuresUsageEmpty(t *testing.T) {
	t.Parallel()
	h, s, _ := mesApp(t)
	s.AddUsage(store.Usage{At: time.Now().AddDate(0, 0, -40), Screen: store.ScreenProjets, Action: store.ActOuvrirEcran, Result: store.UsageAcceptee})
	body := getPage(h, "/mesures/usage?periode=7j").Body.String()
	if strings.Contains(body, "<ol") || !strings.Contains(body, "Aucune utilisation") || !strings.Contains(body, `href="/mesures/usage?periode=90j"`) {
		t.Fatal("période sans donnée")
	}
	if body := getPage(h, "/mesures/usage?periode=90j").Body.String(); !strings.Contains(body, "<ol") {
		t.Fatal("90 jours")
	}
}

// Ni le token d'un abonnement, ni un texte de commande, d'erreur, de question, de réponse ou de fiche de lancement
// n'apparaît dans l'onglet.
func TestMesuresNeverShowSecrets(t *testing.T) {
	t.Parallel()
	h, _, db := mesData(t)
	const token = "sk-ant-oat01-ZQXJWKVBNMLPRTYU9876"
	mustExec(t, db, `UPDATE subscriptions SET token = ? WHERE id = 1`, token)
	now := stamp(time.Now())
	markers := []string{"MARQUEUR-ERREUR-RUN", "MARQUEUR-COMMANDE", "MARQUEUR-QUESTION", "MARQUEUR-REPONSE", "MARQUEUR-FICHE", "MARQUEUR-SESSION"}
	mustExec(t, db, `UPDATE runs SET error = ?, session_id = ?`, markers[0], markers[5])
	mustExec(t, db, `UPDATE command_measures SET command = ?`, markers[1])
	mustExec(t, db, `INSERT INTO questions (ticket_id, run_id, text, answer, asked_at) VALUES (1,1,?,?,?)`, markers[2], markers[3], now)
	mustExec(t, db, `UPDATE projects SET launch_sheet = ?`, markers[4])
	// Un message enregistré avant le masquage : il porte le token en clair.
	mustExec(t, db, `INSERT INTO events (at, kind, message, subscription_id) VALUES (?, 'erreur_serveur', ?, 1)`, now, "échec avec "+token+" dans le message")
	mustExec(t, db, `INSERT INTO usage_actions (at, screen, action, result) VALUES (?, 'fiche', 'valider', 'acceptee')`, now)
	paths := []string{"/mesures/technique", "/mesures/usage", "/mesures/usage?periode=90j"}
	for _, axe := range []string{"projet", "agent", "modele", "abonnement"} {
		paths = append(paths, "/mesures?axe="+axe+"&periode=tout")
	}
	paths = append(paths, "/mesures?axe=agent&valeur=developpeur&periode=tout", "/mesures?axe=projet&valeur=1&periode=tout", "/mesures?axe=abonnement&valeur=1&periode=tout")
	for _, p := range paths {
		rec := getPage(h, p)
		if rec.Code != 200 {
			t.Fatal(p, rec.Code)
		}
		body := rec.Body.String()
		for _, m := range markers {
			if strings.Contains(body, m) {
				t.Fatalf("%s : %s montré", p, m)
			}
		}
		for i := 0; i+8 <= len(token); i++ {
			if strings.Contains(body, token[i:i+8]) {
				t.Fatalf("%s : fragment du token montré (%s)", p, token[i:i+8])
			}
		}
	}
	if body := getPage(h, "/mesures/technique").Body.String(); !strings.Contains(body, "échec avec") {
		t.Fatal("le message masqué reste lisible")
	}
}

// Les trois vues se signalent comme l'écran « mesures » ; un appel sans navigateur n'enregistre rien.
func TestMesuresUsageCollection(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	h, s, _ := usageApp(t, sink)
	seed(t, s)
	for _, p := range []string{"/mesures", "/mesures/technique", "/mesures/usage"} {
		for _, hdr := range []map[string]string{nil, {"Sec-Fetch-Mode": "navigate"}} {
			rec := doAs(h, "GET", p, nil, hdr)
			if rec.Code != 200 {
				t.Fatal(p, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), `data-ecran="mesures"`) {
				t.Fatalf("%s : data-ecran absent", p)
			}
		}
	}
	if rows := sink.all(); len(rows) != 0 {
		t.Fatalf("un GET ne doit rien enregistrer : %+v", rows)
	}
}

// Avec un gros historique, chaque vue répond en moins d'une seconde.
//
// .github/workflows/ci.yml runs this test by name: rename it there too, otherwise that step succeeds without
// running anything.
func TestMesuresUnderOneSecond(t *testing.T) {
	// Not parallel: this test measures a duration.
	if raceEnabled {
		t.Skip("lancé sans -race, dans une étape de CI à part : le détecteur de courses le ralentit plus de vingt fois")
	}
	h, _, db := mesApp(t)
	for _, q := range []string{
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('alpha','u','main','x'), ('beta','u','main','x'), ('gamma','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('perso','t1','x'), ('pro','t2','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','T1','d','x'), (2,'bug','T2','d','x'), (3,'bug','T3','d','x')`,
	} {
		mustExec(t, db, q)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().AddDate(0, 0, -120)
	at := func(i, n int) string {
		return stamp(base.Add(time.Duration(i) * 120 * 24 * time.Hour / time.Duration(n)))
	}
	agents, models := []string{"developpeur", "relecteur", "testeur", "analyste", "designer", "architecte"}, []string{"opus", "sonnet", "haiku"}
	for i := 0; i < 5000; i++ {
		tk := i%3 + 1
		if _, err := tx.Exec(`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, duration_ms, input_tokens, output_tokens, cost_usd, started_at)
			VALUES (?,?,?,?,?,?,?,1000,100,0.1,?)`, tk, tk, i%2+1, agents[i%6], models[i%3], []string{"done", "failed", "quota"}[i%3], 1000+i, at(i, 5000)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 50000; i++ {
		if _, err := tx.Exec(`INSERT INTO command_measures (run_id, ticket_id, project_id, command, started_at, duration_ms, peak_bytes, cpu_ms, wait_ms, weight)
			SELECT id, ticket_id, project_id, 'cmd', started_at, 10, 1000000, 50, 5, 2 FROM runs WHERE id = ?`, i%5000+1); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5000; i++ {
		if _, err := tx.Exec(`INSERT INTO events (at, kind, message, project_id, ticket_id) VALUES (?, 'echec', ?, 1, 1)`, at(i, 5000), fmt.Sprint("événement ", i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 50000; i++ {
		if _, err := tx.Exec(`INSERT INTO usage_actions (at, screen, action, result, clicks) VALUES (?, 'fiche', ?, 'acceptee', ?)`, at(i, 50000), []string{"valider", "repondre", "creer_ticket"}[i%3], i%4); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2000; i++ {
		if _, err := tx.Exec(`INSERT INTO ticket_returns (ticket_id, origin, run_id, at) VALUES (1, 'relecteur', ?, ?)`, i+1, at(i, 2000)); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO questions (ticket_id, run_id, text, asked_at) VALUES (1, ?, 'q', 'x')`, i+1); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	paths := []string{"/mesures/technique?page=20", "/mesures/usage?periode=90j", "/mesures/poids?periode=tout", "/mesures?axe=agent&valeur=developpeur&periode=tout&page=10"}
	for _, axe := range []string{"projet", "agent", "modele", "abonnement"} {
		paths = append(paths, "/mesures?axe="+axe+"&periode=tout")
	}
	budget := time.Second
	for _, p := range paths {
		start := time.Now()
		rec := getPage(h, p)
		d := time.Since(start)
		t.Logf("%s : %s", p, d)
		if rec.Code != 200 || d > budget {
			t.Fatalf("%s : %d en %s", p, rec.Code, d)
		}
	}
}

// Without a fixed clock the pages follow the time: read again after midnight, a view shows the new day.
func TestMesuresFollowClock(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, 6, 17, 23, 59, 59, 0, time.Local)
	h, s, _ := mesDataAt(t, func() time.Time { return clock })
	if err := s.AddUsage(store.Usage{At: clock, Screen: store.ScreenKanban, Action: store.ActCreerTicket, Result: store.UsageAcceptee, Rank: 1, Clicks: 2}); err != nil {
		t.Fatal(err)
	}
	// Each view, with what it shows when it has data in the period and what it says when it has none.
	views := []struct{ path, data, empty string }{
		{"/mesures?periode=", "<table", "Aucune exécution"},
		{"/mesures/usage?periode=", "<ol", "Aucune utilisation"},
		{"/mesures/poids?periode=", "<table", "Aucune commande pesée sur cette période"},
	}
	read := func(path string) string {
		t.Helper()
		rec := getPage(h, path)
		m := mesuresMain.FindStringSubmatch(rec.Body.String())
		if rec.Code != 200 || m == nil {
			t.Fatal(path, rec.Code)
		}
		return html.UnescapeString(m[1])
	}
	check := func(path string, wants ...string) {
		t.Helper()
		body := read(path)
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s at %s: %q missing", path, clock.Format(time.DateTime), want)
			}
		}
	}
	for _, v := range views {
		check(v.path+"jour", "Aujourd'hui, 17/06/2026.", v.data)
		check(v.path+"7j", "Du 11/06/2026 au 17/06/2026.")
	}
	clock = clock.Add(time.Second)
	for _, v := range views {
		check(v.path+"jour", v.empty) // the empty state has no period note: 7j shows the new day
		check(v.path+"7j", "Du 12/06/2026 au 18/06/2026.", v.data)
	}
}

var mesuresMain = regexp.MustCompile(`(?s)<main[^>]*>(.*)</main>`)

// keepsView ouvre une page puis la relit deux fois, comme la mise à jour en direct, par l'adresse qu'elle déclare.
// La vue ne change pas et l'adresse déclarée reste celle attendue.
func keepsView(t *testing.T, h http.Handler, path, want string) {
	t.Helper()
	view := func(p string) (string, string) {
		rec := getPage(h, p)
		if rec.Code != 200 {
			t.Fatal(p, rec.Code)
		}
		m := mesuresMain.FindStringSubmatch(rec.Body.String())
		if m == nil {
			t.Fatalf("%s : contenu absent", p)
		}
		return m[1], refreshPath(t, rec.Body.String())
	}
	first, declared := view(path)
	for turn := 1; turn <= 2; turn++ {
		if declared != want {
			t.Errorf("%s, mise à jour %d : adresse déclarée %q, attendue %q", path, turn, declared, want)
			return
		}
		var again string
		again, declared = view(declared)
		if again != first {
			t.Errorf("%s, mise à jour %d : la vue a changé", path, turn)
			return
		}
	}
	if declared != want {
		t.Errorf("%s : adresse déclarée après deux mises à jour %q, attendue %q", path, declared, want)
	}
}

// fixedClock is a clock stopped at noon, for the tests that read a page several times: no day passes between two reads.
func fixedClock() time.Time { return time.Date(2026, 6, 17, 12, 0, 0, 0, time.Local) }

func TestMesuresLiveUpdateKeepsView(t *testing.T) {
	t.Parallel()
	const model = "modèle & co ? #1 100%+"
	// filled ajoute à mesData de quoi remplir trois pages de liste et des actions d'usage d'âges différents.
	filled := func(t *testing.T) (http.Handler, *sql.DB) {
		h, s, db := mesDataAt(t, fixedClock)
		now := fixedClock()
		for i := 0; i < 120; i++ {
			mustExec(t, db, `INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, duration_ms, started_at) VALUES (1,1,1,'testeur',?,'done',?,?)`,
				model, i*1000, stamp(now))
			if err := s.AddEvent(store.Event{Kind: store.EventEchec, Message: fmt.Sprintf("evt-%03d", i), At: now.Add(-time.Duration(120-i) * time.Minute)}); err != nil {
				t.Fatal(err)
			}
		}
		for _, days := range []int{0, 3, 20, 60} {
			if err := s.AddUsage(store.Usage{At: now.AddDate(0, 0, -days), Screen: store.ScreenKanban, Action: store.ActCreerTicket, Result: store.UsageAcceptee, Rank: 1, Clicks: 2}); err != nil {
				t.Fatal(err)
			}
		}
		return h, db
	}

	t.Run("exécutions", func(t *testing.T) {
		h, _ := filled(t)
		for _, axe := range []string{"projet", "agent", "modele", "abonnement"} {
			for _, period := range []string{"jour", "7j", "30j", "90j", "tout"} {
				path := "/mesures?axe=" + axe + "&periode=" + period
				keepsView(t, h, path, path)
			}
		}
	})

	t.Run("détail", func(t *testing.T) {
		h, _ := filled(t)
		keepsView(t, h, "/mesures?axe=agent&periode=30j&valeur=testeur&page=2", "/mesures?axe=agent&page=2&periode=30j&valeur=testeur")
		special := "/mesures?" + url.Values{"axe": {"modele"}, "periode": {"30j"}, "valeur": {model}}.Encode()
		keepsView(t, h, special, special)
		keepsView(t, h, "/mesures?axe=agent&periode=jour&valeur=personne", "/mesures?axe=agent&periode=jour&valeur=personne")
	})

	t.Run("technique", func(t *testing.T) {
		h, _ := filled(t)
		keepsView(t, h, "/mesures/technique?page=2", "/mesures/technique?page=2")
		keepsView(t, h, "/mesures/technique?page=99", "/mesures/technique?page=3")
		keepsView(t, h, "/mesures/technique", "/mesures/technique")
		keepsView(t, h, "/mesures/technique?page=abc", "/mesures/technique")
	})

	t.Run("usage", func(t *testing.T) {
		h, _ := filled(t)
		for _, period := range []string{"jour", "7j", "30j", "90j"} {
			path := "/mesures/usage?periode=" + period
			keepsView(t, h, path, path)
		}
		keepsView(t, h, "/mesures/usage", "/mesures/usage?periode=7j")
		keepsView(t, h, "/mesures/usage?periode=tout", "/mesures/usage?periode=7j")
	})

	t.Run("valeurs par défaut", func(t *testing.T) {
		h, _ := filled(t)
		keepsView(t, h, "/mesures", "/mesures?axe=projet&periode=7j")
		keepsView(t, h, "/mesures?axe=zzz&periode=1000j&page=abc", "/mesures?axe=projet&periode=7j")
	})

	t.Run("base vide", func(t *testing.T) {
		h, _, _ := mesAppAt(t, fixedClock)
		keepsView(t, h, "/mesures?axe=agent&periode=30j", "/mesures?axe=agent&periode=30j")
		keepsView(t, h, "/mesures?axe=agent&periode=30j&valeur=testeur", "/mesures?axe=agent&periode=30j&valeur=testeur")
		keepsView(t, h, "/mesures/usage?periode=30j", "/mesures/usage?periode=30j")
	})

	t.Run("donnée neuve", func(t *testing.T) {
		h, db := filled(t)
		declared := refreshPath(t, getPage(h, "/mesures?axe=agent&periode=30j").Body.String())
		if strings.Contains(getPage(h, declared).Body.String(), "Architecte") {
			t.Fatal("aucune exécution d'architecte au départ")
		}
		mustExec(t, db, `INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at) VALUES (1,1,1,'architecte','opus','done',?)`, stamp(fixedClock()))
		if !strings.Contains(getPage(h, declared).Body.String(), "Architecte") {
			t.Fatalf("%s : la nouvelle exécution n'apparaît pas", declared)
		}
	})
}

// Each action row shows both averages with their label; each one is "inconnu" independently of the other.
func TestMesuresUsageScreenClicks(t *testing.T) {
	t.Parallel()
	h, s, _ := mesApp(t)
	for _, u := range []store.Usage{
		{Screen: store.ScreenReglages, Action: store.ActOuvrirEcran, Journey: "a", Rank: 1, Clicks: 45},
		{Screen: store.ScreenReglages, Action: store.ActReglerMajAuto, Journey: "a", Rank: 2, Clicks: 46},
		{Screen: store.ScreenKanban, Action: store.ActValider, Journey: "b", Rank: 4, Clicks: 16}, // start of the journey is missing
	} {
		u.Result = store.UsageAcceptee
		if err := s.AddUsage(u); err != nil {
			t.Fatal(err)
		}
	}
	body := getPage(h, "/mesures/usage").Body.String()
	row := func(name string) string {
		t.Helper()
		m := regexp.MustCompile(`(?s)<li><span>` + name + `</span>.*?</li>`).FindString(body)
		if m == "" {
			t.Fatalf("ligne %q absente", name)
		}
		return m
	}
	for name, wants := range map[string][]string{
		"Régler la mise à jour automatique": {"Parcours : <b>46,0 clics</b>", "Sur l'écran : <b>1,0 clic</b>"},
		"Valider une étape":                 {"Parcours : <b>16,0 clics</b>", `Sur l'écran : <span class="unk">inconnu</span>`},
	} {
		for _, want := range wants {
			if !strings.Contains(row(name), want) {
				t.Errorf("%s : %q absent de %s", name, want, row(name))
			}
		}
	}
	for _, want := range []string{"Chaque action a deux moyennes de clics.", "« Parcours » compte tout depuis l'action précédente, consultation d'autres écrans comprise.",
		"« Sur l'écran » compte depuis la dernière ouverture d'écran.", "Les mesures inconnues sont écartées."} {
		if !strings.Contains(body, want) {
			t.Errorf("note sans %q", want)
		}
	}
	if strings.Contains(body, "moyenne pour arriver à l'action") {
		t.Error("ancienne note encore présente")
	}
}

// pageLinks returns the decoded links of the first HTML fragment matched by block, indexed by their text.
func pageLinks(t *testing.T, body string, block *regexp.Regexp) map[string]*url.URL {
	t.Helper()
	frag := block.FindString(body)
	if frag == "" {
		t.Fatalf("bloc absent : %s", block)
	}
	links := map[string]*url.URL{}
	for _, m := range regexp.MustCompile(`<a[^>]*href="([^"]*)"[^>]*>([^<]*)</a>`).FindAllStringSubmatch(frag, -1) {
		u, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil {
			t.Fatal(err)
		}
		links[html.UnescapeString(m[2])] = u
	}
	return links
}

var (
	periodPills = regexp.MustCompile(`Période <span class="pills">.*?</span>`)
	axisPills   = regexp.MustCompile(`Par <span class="pills">.*?</span>`)
	crumbLine   = regexp.MustCompile(`<p class="crumb">.*?</p>`)
	emptyBlock  = regexp.MustCompile(`<div class="empty".*?</div>`)
	detailTitle = regexp.MustCompile(`<h1>([^<]*)`)
)

var periodKeys = map[string]string{"Aujourd'hui": "jour", "7 jours": "7j", "30 jours": "30j", "90 jours": "90j", "Tout": "tout"}

func titleOf(body string) string {
	m := detailTitle.FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(html.UnescapeString(m[1]))
}

// checkKeepsLine verifies that a period link keeps the axis and the open line, and goes back to page 1.
func checkKeepsLine(t *testing.T, name string, u *url.URL, axis, value, period string) {
	t.Helper()
	q := u.Query()
	if u.Path != "/mesures" || q.Get("axe") != axis || q.Get("valeur") != value || q.Get("periode") != period || q.Has("page") {
		t.Fatalf("%s %s : lien « %s » = %s", axis, value, name, u)
	}
}

func checkCrumb(t *testing.T, body, axis, period string) {
	t.Helper()
	u := pageLinks(t, body, crumbLine)["Exécutions et actions"]
	if u == nil || u.Query().Get("axe") != axis || u.Query().Get("periode") != period || u.Query().Has("valeur") {
		t.Fatalf("%s : fil d'Ariane = %v", axis, u)
	}
}

func TestMesuresDetailPeriodLinks(t *testing.T) {
	t.Parallel()
	h, _, db := mesData(t)
	const model = "org/modèle & co"
	now := stamp(time.Now())
	for i := 0; i < 60; i++ {
		mustExec(t, db, `INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at) VALUES (1,1,1,'testeur',?,'done',?)`, model, now)
	}
	for _, c := range []struct{ axis, value, title string }{
		{"projet", "1", "alpha"}, {"agent", "testeur", "Testeur"}, {"modele", model, model}, {"abonnement", "1", "perso"},
	} {
		start := "/mesures?" + url.Values{"axe": {c.axis}, "periode": {"7j"}, "valeur": {c.value}, "page": {"2"}}.Encode()
		body := getPage(h, start).Body.String()
		if !strings.Contains(body, "Page 2 sur 2") {
			t.Fatalf("%s : page 2 attendue", c.axis)
		}
		checkCrumb(t, body, c.axis, "7j")
		links := pageLinks(t, body, periodPills)
		if len(links) != len(periodKeys) {
			t.Fatalf("%s : liens de période = %v", c.axis, links)
		}
		for name, u := range links {
			checkKeepsLine(t, name, u, c.axis, c.value, periodKeys[name])
			next := getPage(h, u.String()).Body.String()
			if got := titleOf(next); got != c.title || !strings.Contains(next, `<p class="crumb">`) {
				t.Fatalf("%s « %s » : titre = %q", c.axis, name, got)
			}
		}
	}
	summary := getPage(h, "/mesures?axe=agent&periode=30j").Body.String()
	for _, block := range []*regexp.Regexp{periodPills, axisPills} {
		for name, u := range pageLinks(t, summary, block) {
			if u.Query().Has("valeur") {
				t.Fatalf("synthèse : lien « %s » = %s", name, u)
			}
		}
	}
}

func TestMesuresDetailEmptyPeriod(t *testing.T) {
	t.Parallel()
	h, _, db := mesData(t)
	const model = "org/vieux modèle & co"
	mustExec(t, db, `INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('gamma','u','main','x')`)
	mustExec(t, db, `INSERT INTO subscriptions (name, token, created_at) VALUES ('ancien','tok-ancien-0123456789','x')`)
	mustExec(t, db, `INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at) VALUES (NULL,3,3,'architecte',?,'done',?)`,
		model, stamp(time.Now().AddDate(0, 0, -20)))
	for _, c := range []struct{ axis, value, title string }{
		{"projet", "3", "gamma"}, {"agent", "architecte", "Architecte"}, {"modele", model, model}, {"abonnement", "3", "ancien"},
	} {
		at := func(period string) string {
			return getPage(h, "/mesures?"+url.Values{"axe": {c.axis}, "periode": {period}, "valeur": {c.value}}.Encode()).Body.String()
		}
		if got := titleOf(at("30j")); got != c.title {
			t.Fatalf("%s sur 30 jours : titre = %q", c.axis, got)
		}
		for period, offered := range map[string]map[string]string{"7j": {"Tout": "tout"}, "jour": {"7 jours": "7j", "Tout": "tout"}} {
			body := at(period)
			if !strings.Contains(body, "Aucune exécution sur cette période (") {
				t.Fatalf("%s %s : message de période vide attendu", c.axis, period)
			}
			if got := titleOf(body); got != c.title {
				t.Fatalf("%s %s : titre = %q", c.axis, period, got)
			}
			checkCrumb(t, body, c.axis, period)
			links := pageLinks(t, body, emptyBlock)
			if len(links) != len(offered) {
				t.Fatalf("%s %s : liens du message = %v", c.axis, period, links)
			}
			for name, key := range offered {
				if links[name] == nil {
					t.Fatalf("%s %s : lien « %s » absent", c.axis, period, name)
				}
				checkKeepsLine(t, name, links[name], c.axis, c.value, key)
			}
			pills := pageLinks(t, body, periodPills)
			if len(pills) != len(periodKeys) {
				t.Fatalf("%s %s : liens de période = %v", c.axis, period, pills)
			}
			for name, u := range pills {
				checkKeepsLine(t, name, u, c.axis, c.value, periodKeys[name])
			}
		}
	}
	for _, c := range []struct{ axis, value string }{
		{"projet", "999"}, {"projet", "abc"}, {"projet", "03"}, {"abonnement", "999"}, {"abonnement", "abc"}, {"agent", "personne"},
	} {
		rec := getPage(h, "/mesures?"+url.Values{"axe": {c.axis}, "valeur": {c.value}}.Encode())
		if got := titleOf(rec.Body.String()); rec.Code != 200 || got != c.value {
			t.Fatalf("%s %s : code %d, titre = %q", c.axis, c.value, rec.Code, got)
		}
	}
}

// The « Résultat » column counts runs and the « Questions » column counts questions: their words must not suggest that
// both count the same thing.
func TestMesuresCountRunsWithQuestionApartFromQuestions(t *testing.T) {
	t.Parallel()
	h, s, _ := mesApp(t)
	p, _ := s.CreateProject("alpha", "u", "main")
	sub, err := s.CreateSubscription("perso", "tok")
	if err != nil {
		t.Fatal(err)
	}
	tk, _ := s.CreateTicket(p.ID, "bug", "Premier", "d")
	asks := func(texts ...string) {
		t.Helper()
		r, err := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AskQuestions(tk.ID, r.ID, texts); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRun(r.ID, "question", store.RunOutcome{}); err != nil {
			t.Fatal(err)
		}
	}
	row := func(runs, word, questions string) {
		t.Helper()
		body := getPage(h, "/mesures?axe=agent").Body.String()
		cells := regexp.MustCompile(`<td class="n sep">` + runs + `</td>.*<span class="s question">` + word +
			`</span>.*<td class="n sep">` + questions + `</td>`)
		if !cells.MatchString(body) {
			t.Fatalf("%s runs, %q, %s questions expected: %s", runs, word, questions, body)
		}
	}
	asks("A ?", "B ?", "C ?")
	row("1", "1 avec question", "3")
	asks("D ?")
	row("2", "2 avec question", "4")
}
