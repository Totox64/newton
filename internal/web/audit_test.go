package web_test

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
)

// auditApp : le projet Newton (1) et un projet ordinaire (2), avec un abonnement et le vrai moteur sans boucle.
func auditApp(t *testing.T) (http.Handler, *store.Store, *memSink) {
	t.Helper()
	sink := &memSink{}
	h, s := proposalApp(t, sink)
	p, err := s.CreateProject("newton", "git@github.com:moi/newton.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	s.SetNewton(p.ID, true)
	s.CreateProject("boutique", "u", "main")
	s.SetLaunch(1, "done", "", "")
	s.SetLaunch(2, "done", "", "")
	s.CreateSubscription("perso", "tok")
	return h, s, sink
}

func wantAll(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("%q absent de la page", w)
		}
	}
	if t.Failed() {
		t.Log(body)
		t.FailNow()
	}
}

const launchButton = `>Lancer un audit</button>`

func TestAuditButtonOnlyOnNewton(t *testing.T) {
	t.Parallel()
	h, _, _ := auditApp(t)
	body := proposalPage(t, h, "/projets/1")
	wantAll(t, body, launchButton, `action="/projets/1/audit"`, `aria-label="Audit"`, "Aucun audit pour l'instant")
	wantAll(t, body, `<button class="quiet">Lancer un audit</button>`, selectionButton(emptyReserveReason))
	other := proposalPage(t, h, "/projets/2")
	if strings.Contains(other, "Lancer un audit") || strings.Contains(other, "Nouvelle sélection") || strings.Contains(other, `aria-label="Audit"`) {
		t.Fatal("audit proposé sur un projet ordinaire")
	}
}

const (
	emptyReserveReason = "La réserve est vide."
	selectionTooltip   = "L'Auditeur revérifie les candidats en réserve et crée au plus 5 propositions, sans rejouer les passes."
)

// selectionButton is the button of the selection alone, disabled for this reason; "" : enabled.
func selectionButton(disabled string) string {
	if disabled == "" {
		return `<button class="quiet" title="` + selectionTooltip + `">Nouvelle sélection dans la réserve</button>`
	}
	return `<button class="quiet" disabled title="` + disabled + `">Nouvelle sélection dans la réserve</button>`
}

// fillReserve leaves these candidates in reserve, through an abandoned audit.
func fillReserve(t *testing.T, s *store.Store, cands []store.Candidate) {
	t.Helper()
	a, ok, err := s.CreateAudit(1, false, time.Now())
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	playPass(t, s, a.ID, cands)
	stopAudit(t, s, a.ID)
	if ok, err := s.AbandonAudit(a.ID, time.Now()); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func stopAudit(t *testing.T, s *store.Store, id int64) {
	t.Helper()
	s.ClaimAudit(id)
	if err := s.FailPass(id, "boum", false, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// startSelection creates a selection alone on the reserve.
func startSelection(t *testing.T, s *store.Store, at time.Time) store.Audit {
	t.Helper()
	a, ok, err := s.CreateSelection(1, at)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	return a
}

// Both buttons are disabled together, with a reason that names what is open.
func TestSelectionButtonStates(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	fillReserve(t, s, found("a"))
	page := func() string { return proposalPage(t, h, "/projets/1") }
	wantAll(t, page(), `<button class="quiet">Lancer un audit</button>`, selectionButton(""), `action="/projets/1/audit/selection"`)

	both := func(reason string) {
		t.Helper()
		wantAll(t, page(), `<button class="quiet" disabled title="`+reason+`">Lancer un audit</button>`, selectionButton(reason))
	}
	check := func(a store.Audit, running, waiting, stopped string) {
		t.Helper()
		both(waiting)
		s.ClaimAudit(a.ID)
		both(running)
		stopAudit(t, s, a.ID)
		both(stopped)
		if ok, err := s.AbandonAudit(a.ID, time.Now()); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	a, _, _ := s.CreateAudit(1, false, time.Now())
	check(a, "Un audit est déjà en cours.", "Un audit est déjà en attente.",
		"Un audit est arrêté : relance-le ou abandonne-le dans « À traiter ».")
	check(startSelection(t, s, time.Now()), "Une sélection est déjà en cours.", "Une sélection est déjà en attente.",
		"Une sélection est arrêtée : relance-la ou abandonne-la dans « À traiter ».")
}

func TestSelectionLaunchAndRefusals(t *testing.T) {
	t.Parallel()
	h, s, sink := auditApp(t)
	refused := func(path, message string) {
		t.Helper()
		rec := doAs(h, "POST", path, nil, nav)
		if rec.Code != 422 {
			t.Fatal(rec.Code, rec.Body.String())
		}
		wantAll(t, rec.Body.String(), `<p class="msg error" role="alert">`+message+`</p>`)
	}
	refused("/projets/1/audit/selection", emptyReserveReason)
	refused("/projets/2/audit/selection", "Un audit ne porte que sur le projet Newton.")
	if _, ok, _ := s.OpenAudit(); ok {
		t.Fatal("une demande refusée a lancé quelque chose")
	}
	fillReserve(t, s, found("a"))
	rec := doAs(h, "POST", "/projets/1/audit/selection", nil, nav)
	if rec.Code != 303 || rec.Header().Get("Location") != "/projets/1" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	a, ok, _ := s.OpenAudit()
	if !ok || !a.SelectionOnly || a.ProjectID != 1 {
		t.Fatalf("%+v", a)
	}
	refused("/projets/1/audit/selection", "Une sélection est déjà en cours ou arrêtée.")
	refused("/projets/1/audit", "Une sélection est déjà en cours ou arrêtée.")
	stopAudit(t, s, a.ID)
	s.AbandonAudit(a.ID, time.Now())
	s.CreateAudit(1, false, time.Now())
	refused("/projets/1/audit/selection", "Un audit est déjà en cours ou arrêté.")

	var got []string
	for _, u := range sink.all() {
		if u.Screen != store.ScreenKanban {
			t.Errorf("%+v", u)
		}
		got = append(got, fmt.Sprintf("%s %s %d", u.Action, u.Result, u.ProjectID))
	}
	want := "lancer_selection refusee 1,lancer_selection refusee 2,lancer_selection acceptee 1," +
		"lancer_selection refusee 1,lancer_audit refusee 1,lancer_selection refusee 1"
	if strings.Join(got, ",") != want {
		t.Fatal(got)
	}
}

func TestAuditLaunchAndRefusals(t *testing.T) {
	t.Parallel()
	h, s, sink := auditApp(t)
	if rec := doAs(h, "POST", "/projets/2/audit", nil, nav); rec.Code != 422 || !strings.Contains(rec.Body.String(), "que sur le projet Newton") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := do(h, "POST", "/projets/99/audit", nil); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
	rec := doAs(h, "POST", "/projets/1/audit", nil, nav)
	if rec.Code != 303 || rec.Header().Get("Location") != "/projets/1" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if a, ok, _ := s.OpenAudit(); !ok || a.ProjectID != 1 || a.Auto {
		t.Fatalf("%+v", a)
	}
	rec = doAs(h, "POST", "/projets/1/audit", nil, nav)
	if rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	wantAll(t, rec.Body.String(), `<p class="msg error" role="alert">Un audit est déjà en cours ou arrêté.</p>`)
	body := proposalPage(t, h, "/projets/1")
	wantAll(t, body, `disabled title="Un audit est déjà en attente."`)

	rows := sink.all()
	if len(rows) != 3 {
		t.Fatalf("%+v", rows)
	}
	for i, want := range []struct {
		project int64
		result  string
	}{{2, store.UsageRefusee}, {1, store.UsageAcceptee}, {1, store.UsageRefusee}} {
		u := rows[i]
		if u.Action != store.ActLancerAudit || u.Screen != store.ScreenKanban || u.ProjectID != want.project || u.Result != want.result {
			t.Errorf("%d : %+v", i, u)
		}
	}
}

func chip(name, class, state string) string {
	return fmt.Sprintf(`<li class="%s" title="%s" aria-label="%s : %s">%s</li>`, class, state, name, state, name)
}

// found builds the candidates of a pass.
func found(titles ...string) []store.Candidate {
	var out []store.Candidate
	for _, title := range titles {
		out = append(out, store.Candidate{Kind: "bug", Title: title, Description: "d"})
	}
	return out
}

func many(n int) []store.Candidate {
	return found(slices.Repeat([]string{"t"}, n)...)
}

// playPass claims the pending pass of an audit and finishes it with these candidates.
func playPass(t *testing.T, s *store.Store, id int64, cands []store.Candidate) {
	t.Helper()
	s.ClaimAudit(id)
	if err := s.FinishPass(id, cands, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// playSelection claims the selection and creates the first created candidates, discards the next discarded ones.
func playSelection(t *testing.T, s *store.Store, id int64, created, discarded int, at time.Time) {
	t.Helper()
	cands, err := s.Candidates(1)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, c := range cands {
		ids = append(ids, c.ID)
	}
	s.ClaimAudit(id)
	if err := s.FinishSelection(id, ids[:created], ids[created:created+discarded], func(int64, []byte) error { return nil }, at); err != nil {
		t.Fatal(err)
	}
}

// emptyReserve discards every candidate left, through a fresh audit.
func emptyReserve(t *testing.T, s *store.Store) {
	t.Helper()
	a, ok, err := s.CreateAudit(1, false, time.Now())
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	for range store.AuditPasses {
		playPass(t, s, a.ID, nil)
	}
	if got, _ := s.Audit(a.ID); got.State != store.AuditDone {
		cands, _ := s.Candidates(1)
		playSelection(t, s, a.ID, 0, len(cands), time.Now())
	}
}

func TestAuditBlockStates(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	at := time.Date(2026, 12, 21, 9, 8, 0, 0, time.Local)
	a, _, _ := s.CreateAudit(1, false, at)
	page := func() string { return proposalPage(t, h, "/projets/1") }

	wantAll(t, page(), "en attente", "Audit 1 · lancé le 21/12 à 09:08", "La passe <b>fiabilité</b>", "Elle partira seule",
		chip("Fiabilité", "wait", "en attente"), chip("Sélection", "sel", "à venir"))

	s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	wantAll(t, page(), "La passe <b>fiabilité</b> attend", "⏳ quota, reprise")
	s.SetExhaustedUntil(1, 0)

	s.ClaimAudit(a.ID)
	wantAll(t, page(), "Passe <b>fiabilité</b> en cours · aucun candidat trouvé jusque-là.")
	s.ReleaseAudit(a.ID)
	playPass(t, s, a.ID, found("a", "b"))
	s.ClaimAudit(a.ID)
	wantAll(t, page(), "en cours", "Passe <b>usage</b> en cours · 2 candidats trouvés jusque-là.",
		chip("Fiabilité", "done", "faite"), chip("Usage", "now", "en cours"), chip("Tokens", "", "à venir"),
		chip("Sélection", "sel", "à venir"), `disabled title="Un audit est déjà en cours."`)
	if strings.Contains(page(), "sur 5 au plus") {
		t.Fatal("ancien texte")
	}

	s.FailPass(a.ID, "boum", true, at)
	s.ClaimAudit(a.ID)
	wantAll(t, page(), "Passe <b>usage</b> relancée après un échec")

	s.FailPass(a.ID, "boum", false, at.Add(11*time.Minute))
	wantAll(t, page(), "arrêté", "Audit 1 · arrêté le 21/12 à 09:19",
		"Passe <b>usage</b> en échec deux fois · aucune proposition créée, 2 candidats gardés.",
		`href="/a-traiter?audit=1"`, chip("Usage", "fail", "en échec"), chip("Tokens", "skip", "non lancée"),
		chip("Sélection", "skip sel", "non lancée"), `disabled title="Un audit est arrêté`)

	s.AbandonAudit(a.ID, at)
	body := page()
	wantAll(t, body, "abandonné le 21/12", "<p>Aucune proposition créée. 2 candidats gardés pour le prochain audit.</p>",
		chip("Usage", "fail", "en échec"))
	if strings.Contains(body, "disabled") {
		t.Fatal("bouton désactivé après abandon")
	}

	// The second audit finds 13 candidates on top of the 2 in reserve.
	b, _, _ := s.CreateAudit(1, false, at)
	playPass(t, s, b.ID, many(13))
	for range 3 {
		playPass(t, s, b.ID, nil)
	}
	wantAll(t, page(), "La <b>sélection</b> part au prochain passage. Elle partira seule.",
		chip("Ergonomie", "done", "faite"), chip("Sélection", "wait sel", "en attente"))
	s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	wantAll(t, page(), "La <b>sélection</b> attend", "⏳ quota, reprise")
	s.SetExhaustedUntil(1, 0)
	s.ClaimAudit(b.ID)
	wantAll(t, page(), "<b>Sélection</b> en cours · 13 candidats trouvés par les passes, 2 en réserve à revérifier.",
		chip("Sélection", "now sel", "en cours"))
	s.FailPass(b.ID, "boum", true, at)
	s.ClaimAudit(b.ID)
	wantAll(t, page(), "<b>Sélection</b> relancée après un échec")
	s.FailPass(b.ID, "boum", false, at)
	wantAll(t, page(), "<b>Sélection</b> en échec deux fois · aucune proposition créée, 13 candidats gardés.",
		chip("Sélection", "fail sel", "en échec"))
	s.RetryAudit(b.ID)
	playSelection(t, s, b.ID, 5, 1, at)
	wantAll(t, page(), "terminé le 21/12", "<p><b>5 propositions créées</b>, 9 gardées pour le prochain audit, 1 écartée.</p>",
		chip("Sélection", "done sel", "faite"))
	if strings.Contains(page(), "Plafond atteint") {
		t.Fatal("mention de plafond")
	}

	// Zero is written « aucune ».
	c, _, _ := s.CreateAudit(1, false, at)
	for range store.AuditPasses {
		playPass(t, s, c.ID, nil)
	}
	playSelection(t, s, c.ID, 0, 9, at)
	wantAll(t, page(), "<p><b>Aucune proposition créée</b>, aucune gardée pour le prochain audit, 9 écartées.</p>")

	d, _, _ := s.CreateAudit(1, false, at)
	playPass(t, s, d.ID, found("x"))
	for range 3 {
		playPass(t, s, d.ID, nil)
	}
	playSelection(t, s, d.ID, 1, 0, at)
	wantAll(t, page(), "<p><b>1 proposition créée</b>, aucune gardée pour le prochain audit, aucune écartée.</p>")

	// Nothing found and an empty reserve: no selection.
	emptyReserve(t, s)
	wantAll(t, page(), "<b>Rien à proposer.</b> Aucun ticket créé.", chip("Tokens", "done", "faite"),
		chip("Sélection", "skip sel", "non lancée"))
}

// rawDB opens the database behind the store, to write rows that only an earlier version could leave.
func rawDB(t *testing.T, data string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(data, "newton.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// An audit closed before the selection step is displayed as before.
func TestAuditBlockBeforeSelection(t *testing.T) {
	t.Parallel()
	h, _, _, data := auditAppData(t)
	db := rawDB(t, data)
	page := func() string { return proposalPage(t, h, "/projets/1") }
	insert := func(state, pass string, created, discarded int) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO audits (project_id, state, pass, created, discarded, started_at, ended_at, with_selection)
			VALUES (1, ?, ?, ?, ?, 1, 1, 0)`, state, pass, created, discarded); err != nil {
			t.Fatal(err)
		}
	}
	insert("done", "usage", 5, 2)
	body := page()
	wantAll(t, body, "<p><b>5 propositions créées</b>, 2 écartées. Plafond atteint : les passes suivantes n'ont pas été lancées.</p>",
		chip("Usage", "done", "faite"), chip("Tokens", "skip", "non lancée"))
	if strings.Contains(body, "Sélection") || strings.Contains(body, "gardée") {
		t.Fatal(body)
	}
	insert("done", "ergonomie", 0, 2)
	wantAll(t, page(), "<p><b>Aucune proposition créée</b>, 2 écartées.</p>")
	insert("done", "ergonomie", 2, 0)
	wantAll(t, page(), "<p><b>2 propositions créées</b>, 0 écartée.</p>")
	insert("done", "ergonomie", 0, 0)
	wantAll(t, page(), "<b>Rien à proposer.</b> Aucun ticket créé.")
	insert("abandoned", "usage", 2, 0)
	wantAll(t, page(), "<p>2 propositions créées, gardées.</p>")
}

// An audit still open when Newton is updated may already have created proposals: the texts say so.
func TestAuditOpenDuringUpdate(t *testing.T) {
	t.Parallel()
	h, s, _, data := auditAppData(t)
	a, _, _ := s.CreateAudit(1, false, time.Now())
	playPass(t, s, a.ID, found("a"))
	if _, err := rawDB(t, data).Exec(`UPDATE audits SET created = 2`); err != nil {
		t.Fatal(err)
	}
	s.ClaimAudit(a.ID)
	s.FailPass(a.ID, "x", false, time.Now())
	wantAll(t, proposalPage(t, h, "/projets/1"), "Passe <b>usage</b> en échec deux fois · 2 propositions déjà créées, 1 candidat gardé.")
	wantAll(t, proposalPage(t, h, "/a-traiter"), "« Relancer » reprend à la passe usage et garde le candidat déjà trouvé.",
		"« Abandonner » clôt l'audit sans créer d'autre proposition : ce candidat va dans la réserve.",
		"Les propositions déjà créées (2) restent.")
	s.AbandonAudit(a.ID, time.Now())
	wantAll(t, proposalPage(t, h, "/projets/1"), "<p>2 propositions déjà créées. 1 candidat gardé pour le prochain audit.</p>")
}

// The reserve is only a number: no screen shows a candidate.
func TestReserveStaysInvisible(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	a, _, _ := s.CreateAudit(1, false, time.Now())
	playPass(t, s, a.ID, []store.Candidate{{Kind: "bug", Title: "TITRE-CACHÉ", Description: "DESCRIPTION-CACHÉE"}})
	s.ClaimAudit(a.ID)
	s.FailPass(a.ID, "x", false, time.Now())
	hidden := func() {
		t.Helper()
		for _, path := range []string{"/projets/1", "/a-traiter"} {
			if body := do(h, "GET", path, nil).Body.String(); strings.Contains(body, "CACHÉ") {
				t.Fatal("candidat visible sur", path)
			}
		}
	}
	hidden()
	s.AbandonAudit(a.ID, time.Now())
	hidden()
}

func TestAuditRunsTableApartFromScout(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	scout, _ := s.StartProjectRun(1, 1, "eclaireur", "haiku")
	s.FinishRun(scout.ID, "done", store.RunOutcome{})
	body := proposalPage(t, h, "/projets/1")
	if strings.Contains(body, "Exécutions de l'Auditeur") {
		t.Fatal("tableau vide affiché")
	}
	a, _, _ := s.CreateAudit(1, false, time.Now())
	run, _ := s.StartProjectRun(1, 1, "auditeur", "opus")
	s.AddAuditRun(a.ID, run.ID, store.PassUsage)
	s.FinishRun(run.ID, "quota", store.RunOutcome{})
	again, _ := s.StartProjectRun(1, 1, "auditeur", "opus")
	s.AddAuditRun(a.ID, again.ID, store.PassUsage)
	body = proposalPage(t, h, "/projets/1")
	scoutPart, auditPart, ok := strings.Cut(body, "<h2>Exécutions de l'Auditeur</h2>")
	_, scoutPart, ok2 := strings.Cut(scoutPart, "<h2>Exécutions de l'Éclaireur</h2>")
	if !ok || !ok2 || strings.Contains(scoutPart, "<td>Auditeur</td>") || strings.Contains(auditPart, "<td>Éclaireur</td>") {
		t.Fatal(body)
	}
	wantAll(t, auditPart, "<td>Auditeur</td>", "Audit 1 · passe usage")
	choice, _ := s.StartProjectRun(1, 1, "auditeur", "opus")
	s.AddAuditRun(a.ID, choice.ID, store.PassSelection)
	wantAll(t, proposalPage(t, h, "/projets/1"), "Audit 1 · sélection")
	if strings.Contains(auditPart, "reprise de la session") {
		t.Fatal("note de reprise fausse pour l'Auditeur")
	}
}

func TestAuditInInbox(t *testing.T) {
	t.Parallel()
	h, s, sink := auditApp(t)
	backlog, _ := s.CreateTicket(2, "bug", "Arrêté au Backlog", "d")
	s.UpdateTicket(backlog.ID, func(x *store.Ticket) { x.State, x.Error = "failed", "x" })
	proposal, _ := s.CreateProposal(1, "bug", "Une proposition", "d", store.Origin{Audit: "1", Pass: "usage"})
	stop := func() store.Audit {
		t.Helper()
		a, ok, err := s.CreateAudit(1, false, time.Now())
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		playPass(t, s, a.ID, found("x", "y"))
		s.ClaimAudit(a.ID)
		s.FailPass(a.ID, "durée maximale dépassée", false, time.Now())
		return a
	}
	a := stop()
	body := proposalPage(t, h, "/a-traiter")
	wantAll(t, body, "À traiter · 3", "Audit arrêté · newton", "Audit 1 : passe usage en échec")
	i, j, k := strings.Index(body, "Arrêté au Backlog"), strings.Index(body, "Audit arrêté · newton"), strings.Index(body, "Une proposition")
	if !(i < j && j < k) {
		t.Fatal("ordre : tickets, audit, propositions", i, j, k)
	}

	body = proposalPage(t, h, fmt.Sprintf("/a-traiter?audit=%d", a.ID))
	wantAll(t, body, "Passe usage : durée maximale dépassée", `action="/projets/1/audit/relancer"`, `action="/projets/1/audit/abandonner"`,
		">Relancer</button>", ">Abandonner</button>", chip("Usage", "fail", "en échec"), chip("Sélection", "skip sel", "non lancée"),
		"« Relancer » reprend à la passe usage et garde les 2 candidats déjà trouvés.",
		"« Abandonner » clôt l'audit sans créer de proposition : ces 2 candidats vont dans la réserve.",
		`data-path="/a-traiter?audit=1"`)
	if strings.Contains(body, "encore permises") || strings.Contains(body, "déjà créées") {
		t.Fatal(body)
	}
	if strings.Contains(body, "/tickets/0") {
		t.Fatal("lien vers un ticket inexistant")
	}
	// Un ticket choisi reste affiché.
	wantAll(t, proposalPage(t, h, fmt.Sprintf("/a-traiter?ticket=%d", proposal.ID)), fmt.Sprintf(`href="/tickets/%d">Ouvrir la fiche`, proposal.ID))

	back := url.Values{"retour": {"/a-traiter"}}
	rec := doAs(h, "POST", "/projets/1/audit/relancer", back, nav)
	if rec.Code != 303 || rec.Header().Get("Location") != "/a-traiter" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if strings.Contains(proposalPage(t, h, "/a-traiter"), "Audit arrêté") {
		t.Fatal("l'entrée reste après « Relancer »")
	}
	if rec := doAs(h, "POST", "/projets/1/audit/relancer", back, nav); rec.Code != 422 {
		t.Fatal(rec.Code)
	}
	s.ClaimAudit(a.ID)
	s.FailPass(a.ID, "x", false, time.Now())
	if rec := doAs(h, "POST", "/projets/1/audit/abandonner", back, nav); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
	if strings.Contains(proposalPage(t, h, "/a-traiter"), "Audit arrêté") {
		t.Fatal("l'entrée reste après « Abandonner »")
	}
	var got []string
	for _, u := range sink.all() {
		if u.ProjectID != 1 || u.TicketID != 0 {
			t.Errorf("%+v", u)
		}
		got = append(got, u.Action+" "+u.Result)
	}
	if strings.Join(got, ",") != "relancer_audit acceptee,relancer_audit refusee,abandonner_audit acceptee" {
		t.Fatal(got)
	}
}

func TestSelectionFailedInInbox(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	a, _, _ := s.CreateAudit(1, false, time.Now())
	playPass(t, s, a.ID, many(13))
	for range 3 {
		playPass(t, s, a.ID, nil)
	}
	s.ClaimAudit(a.ID)
	s.FailPass(a.ID, "réponse illisible", false, time.Now())
	wantAll(t, proposalPage(t, h, "/a-traiter"), "<h1>Audit 1 : sélection en échec</h1>", "Sélection : réponse illisible",
		"« Relancer » reprend à la sélection, sans rejouer les passes.",
		"« Abandonner » clôt l'audit sans créer de proposition : les 13 candidats trouvés vont dans la réserve.",
		chip("Sélection", "fail sel", "en échec"))
}

func TestAuditAloneRedirectsHome(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	a, _, _ := s.CreateAudit(1, false, time.Now())
	s.ClaimAudit(a.ID)
	s.FailPass(a.ID, "x", false, time.Now())
	if rec := do(h, "GET", "/", nil); rec.Header().Get("Location") != "/a-traiter" {
		t.Fatal(rec.Header().Get("Location"))
	}
	wantAll(t, proposalPage(t, h, "/projets"), "À traiter · 1")
}

func TestMachineNamesTheAuditeur(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	s.CreateProject("newton", "u", "main")
	fe.sched = engine.SchedState{Capacity: 10, Used: 5, Free: 5, Agents: 2, MaxAgents: 5, Running: []engine.SchedCmd{
		{ProjectID: 1, Scout: true, Agent: "auditeur", Command: "newton mesures tokens", Weight: 3},
		{ProjectID: 1, Scout: true, Agent: "eclaireur", Command: "make test", Weight: 2},
	}}
	wantAll(t, proposalPage(t, h, "/projets"), "Auditeur · newton", "Éclaireur · newton")
}

// noPasses fails if the block shows one of the four passes, or the arrow of the selection of a full audit.
func noPasses(t *testing.T, body string) {
	t.Helper()
	for _, pass := range []string{"Fiabilité", "Usage", "Tokens", "Ergonomie"} {
		if strings.Contains(body, `aria-label="`+pass+` : `) {
			t.Fatal("passe affichée :", pass)
		}
	}
	if strings.Contains(body, `sel" title=`) {
		t.Fatal("flèche de la sélection d'un audit complet")
	}
}

func TestSelectionBlockStates(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	fillReserve(t, s, many(4))
	at := time.Date(2026, 12, 24, 10, 5, 0, 0, time.Local)
	a := startSelection(t, s, at)
	page := func(wants ...string) {
		t.Helper()
		body := proposalPage(t, h, "/projets/1")
		wantAll(t, body, wants...)
		noPasses(t, body)
		if strings.Contains(body, fmt.Sprintf("Audit %d ·", a.ID)) {
			t.Fatal("numéro d'audit affiché")
		}
	}
	page(`<span class="badge pause">en attente</span><span class="muted">Sélection seule · lancée le 24/12 à 10:05</span>`,
		chip("Sélection", "wait", "en attente"), "La <b>sélection</b> part au prochain passage. Elle partira seule.")
	s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	page("La <b>sélection</b> attend", "⏳ quota, reprise")
	s.SetExhaustedUntil(1, 0)

	s.ClaimAudit(a.ID)
	page(`<span class="badge ok">en cours</span>`, chip("Sélection", "now", "en cours"),
		"<p><b>Sélection</b> en cours · 4 candidats en réserve à revérifier.</p>")
	s.FailPass(a.ID, "boum", true, at)
	s.ClaimAudit(a.ID)
	page("<p><b>Sélection</b> relancée après un échec · 4 candidats en réserve à revérifier.</p>")
	s.FailPass(a.ID, "boum", false, at.Add(14*time.Minute))
	page(`<span class="badge stopf">arrêtée</span><span class="muted">Sélection seule · arrêtée le 24/12 à 10:19</span>`,
		chip("Sélection", "fail", "en échec"),
		`<p><b>Sélection</b> en échec deux fois · aucune proposition créée, la réserve est intacte. <a href="/a-traiter?audit=2">Voir dans « À traiter » →</a></p>`)
	s.AbandonAudit(a.ID, at.Add(25*time.Minute))
	page(`<span class="badge pause">abandonnée</span><span class="muted">Sélection seule · abandonnée le 24/12 à 10:30</span>`,
		chip("Sélection", "fail", "en échec"), "<p>Aucune proposition créée. La réserve est intacte.</p>")

	a = startSelection(t, s, at)
	playSelection(t, s, a.ID, 2, 1, at.Add(7*time.Minute))
	page(`<span class="badge ok">terminée</span><span class="muted">Sélection seule · terminée le 24/12 à 10:12</span>`,
		chip("Sélection", "done", "faite"), "<p><b>2 propositions créées</b>, 1 candidat gardé en réserve, 1 écarté.</p>")

	a = startSelection(t, s, at)
	playSelection(t, s, a.ID, 0, 1, at)
	page("<p><b>Aucune proposition créée</b>, aucun candidat gardé en réserve, 1 écarté.</p>", selectionButton(emptyReserveReason))

	fillReserve(t, s, many(3))
	a = startSelection(t, s, at)
	playSelection(t, s, a.ID, 1, 0, at)
	page("<p><b>1 proposition créée</b>, 2 candidats gardés en réserve, aucun écarté.</p>")
}

func TestSelectionRunNote(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	fillReserve(t, s, found("a"))
	a := startSelection(t, s, time.Now())
	run, err := s.StartProjectRun(1, 1, "auditeur", "opus")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddAuditRun(a.ID, run.ID, store.PassSelection); err != nil {
		t.Fatal(err)
	}
	body := proposalPage(t, h, "/projets/1")
	_, table, ok := strings.Cut(body, "<h2>Exécutions de l'Auditeur</h2>")
	if !ok {
		t.Fatal(body)
	}
	wantAll(t, table, "<td>Auditeur</td>", "Sélection seule")
	if strings.Contains(table, fmt.Sprintf("Audit %d · ", a.ID)) {
		t.Fatal("numéro d'audit affiché")
	}
}

func TestSelectionFailedAloneInInbox(t *testing.T) {
	t.Parallel()
	h, s, _ := auditApp(t)
	fillReserve(t, s, found("a", "b"))
	at := time.Date(2026, 12, 24, 10, 5, 0, 0, time.Local)
	stop := func() store.Audit {
		t.Helper()
		a := startSelection(t, s, at)
		s.ClaimAudit(a.ID)
		if err := s.FailPass(a.ID, "réponse illisible", false, at); err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := stop()
	body := proposalPage(t, h, "/a-traiter")
	wantAll(t, body, "Sélection arrêtée · newton", "<b>Sélection dans la réserve</b>", "<h1>Sélection dans la réserve</h1>",
		"newton · lancée à la main le 24/12 à 10:05 · Auditeur", "<h2>Sélection arrêtée</h2>", "Sélection : réponse illisible",
		"« Relancer » rejoue la sélection. « Abandonner » la clôt sans créer de proposition : la réserve reste intacte. Tant qu'elle est arrêtée, aucun audit ni autre sélection ne peut partir.",
		chip("Sélection", "fail", "en échec"), ">Relancer</button>", ">Abandonner</button>",
		`action="/projets/1/audit/relancer"`, `action="/projets/1/audit/abandonner"`, fmt.Sprintf(`data-path="/a-traiter?audit=%d"`, a.ID))
	noPasses(t, body)
	if strings.Contains(body, "Audit arrêté") || strings.Contains(body, fmt.Sprintf("Audit %d", a.ID)) {
		t.Fatal(body)
	}

	back := url.Values{"retour": {"/a-traiter"}}
	if rec := doAs(h, "POST", "/projets/1/audit/relancer", back, nav); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if got, _ := s.Audit(a.ID); got.State != store.AuditIdle {
		t.Fatalf("%+v", got)
	}
	s.ClaimAudit(a.ID)
	s.FailPass(a.ID, "x", false, at)
	if rec := doAs(h, "POST", "/projets/1/audit/abandonner", back, nav); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if n, _ := s.ReserveCount(1); n != 2 || strings.Contains(proposalPage(t, h, "/a-traiter"), "Sélection arrêtée") {
		t.Fatal(n)
	}
}
