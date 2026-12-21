package web_test

import (
	"fmt"
	"net/http"
	"net/url"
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
	h, _, _ := auditApp(t)
	body := proposalPage(t, h, "/projets/1")
	wantAll(t, body, launchButton, `action="/projets/1/audit"`, `aria-label="Audit"`, "Aucun audit pour l'instant")
	if strings.Contains(body, "disabled") {
		t.Fatal("bouton désactivé sans audit")
	}
	other := proposalPage(t, h, "/projets/2")
	if strings.Contains(other, "Lancer un audit") || strings.Contains(other, `aria-label="Audit"`) {
		t.Fatal("audit proposé sur un projet ordinaire")
	}
}

func TestAuditLaunchAndRefusals(t *testing.T) {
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

func TestAuditBlockStates(t *testing.T) {
	h, s, _ := auditApp(t)
	at := time.Date(2026, 12, 21, 9, 8, 0, 0, time.Local)
	two := []store.NewProposal{{Kind: "bug", Title: "a", Description: "d"}, {Kind: "bug", Title: "b", Description: "d"}}
	a, _, _ := s.CreateAudit(1, false, at)
	page := func() string { return proposalPage(t, h, "/projets/1") }

	wantAll(t, page(), "en attente", "Audit 1 · lancé le 21/12 à 09:08", "La passe <b>fiabilité</b>", "Elle partira seule",
		chip("Fiabilité", "", "à venir"))

	s.SetExhaustedUntil(1, time.Now().Add(time.Hour).Unix())
	wantAll(t, page(), "La passe <b>fiabilité</b> attend", "⏳ quota, reprise")
	s.SetExhaustedUntil(1, 0)

	s.ClaimAudit(a.ID)
	s.FinishPass(a.ID, two, 0, false, at)
	s.ClaimAudit(a.ID)
	wantAll(t, page(), "en cours", "Passe <b>usage</b> en cours · 2 propositions créées sur 5 au plus.",
		chip("Fiabilité", "done", "faite"), chip("Usage", "now", "en cours"), chip("Tokens", "", "à venir"),
		`disabled title="Un audit est déjà en cours."`)

	s.FailPass(a.ID, "boum", true, at)
	s.ClaimAudit(a.ID)
	wantAll(t, page(), "Passe <b>usage</b> relancée après un échec")

	s.FailPass(a.ID, "boum", false, at.Add(11*time.Minute))
	wantAll(t, page(), "arrêté", "Audit 1 · arrêté le 21/12 à 09:19", "Passe <b>usage</b> en échec deux fois · 2 propositions gardées.",
		`href="/a-traiter?audit=1"`, chip("Usage", "fail", "en échec"), chip("Tokens", "skip", "non lancée"),
		`disabled title="Un audit est arrêté`)

	s.AbandonAudit(a.ID, at)
	body := page()
	wantAll(t, body, "abandonné le 21/12", "2 propositions créées, gardées.", chip("Usage", "fail", "en échec"))
	if strings.Contains(body, "disabled") {
		t.Fatal("bouton désactivé après abandon")
	}

	finish := func(created []store.NewProposal, discarded int, capped bool) {
		t.Helper()
		b, ok, err := s.CreateAudit(1, false, at)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		for {
			s.ClaimAudit(b.ID)
			if err := s.FinishPass(b.ID, created, discarded, capped, at); err != nil {
				t.Fatal(err)
			}
			created, discarded = nil, 0
			if got, _ := s.Audit(b.ID); got.State == store.AuditDone {
				return
			}
		}
	}
	finish(nil, 0, false)
	wantAll(t, page(), "terminé le 21/12", "<b>Rien à proposer.</b> Aucun ticket créé.", chip("Tokens", "done", "faite"))
	finish(nil, 2, false)
	wantAll(t, page(), "<b>Aucune proposition créée</b>, 2 écartées.")
	finish(two, 1, false)
	wantAll(t, page(), "<b>2 propositions créées</b>, 1 écartée.")
	five := append(append([]store.NewProposal{}, two...), two[0], two[0], two[0])
	finish(five, 2, true)
	wantAll(t, page(), "<b>5 propositions créées</b>, 2 écartées.", "Plafond atteint : les passes suivantes n'ont pas été lancées.",
		chip("Usage", "skip", "non lancée"))
}

func TestAuditRunsTableApartFromScout(t *testing.T) {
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
	if strings.Contains(auditPart, "reprise de la session") {
		t.Fatal("note de reprise fausse pour l'Auditeur")
	}
}

func TestAuditInInbox(t *testing.T) {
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
		s.ClaimAudit(a.ID)
		s.FinishPass(a.ID, nil, 0, false, time.Now())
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
		">Relancer</button>", ">Abandonner</button>", chip("Usage", "fail", "en échec"), "5 propositions encore permises",
		`data-path="/a-traiter?audit=1"`)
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

func TestAuditAloneRedirectsHome(t *testing.T) {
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
	h, s, fe, _ := app(t)
	s.CreateProject("newton", "u", "main")
	fe.sched = engine.SchedState{Capacity: 10, Used: 5, Free: 5, Agents: 2, MaxAgents: 5, Running: []engine.SchedCmd{
		{ProjectID: 1, Scout: true, Agent: "auditeur", Command: "newton mesures tokens", Weight: 3},
		{ProjectID: 1, Scout: true, Agent: "eclaireur", Command: "make test", Weight: 2},
	}}
	wantAll(t, proposalPage(t, h, "/projets"), "Auditeur · newton", "Éclaireur · newton")
}
