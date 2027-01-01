package web_test

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
	"newton/internal/workflow"
)

// fakeEngine enregistre chaque appel et rend l'erreur next si elle est définie.
type fakeEngine struct {
	mu      sync.Mutex
	calls   []string
	next    error
	test    runner.Result
	testErr error
	data    string
	qs      engine.QuotaState // état du plafond rendu par QuotaStatus
	sched   engine.SchedState // état des points rendu par Sched
}

func (f *fakeEngine) log(format string, args ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
	return f.next
}
func (f *fakeEngine) reset() {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}
func (f *fakeEngine) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeEngine) Wake()                           { f.log("Wake") }
func (f *fakeEngine) Answer(id int64, a string) error { return f.log("Answer %d %s", id, a) }
func (f *fakeEngine) AnswerAll(id int64, answers []store.Answer) error {
	pairs := ""
	for _, a := range answers {
		pairs += fmt.Sprintf(" %d=%s", a.QuestionID, a.Text)
	}
	return f.log("AnswerAll %d%s", id, pairs)
}
func (f *fakeEngine) Validate(id int64) error { return f.log("Validate %d", id) }
func (f *fakeEngine) TreatFinding(id, finding int64, _ bool) error {
	return f.log("TreatFinding %d %d", id, finding)
}
func (f *fakeEngine) ValidateProposal(id int64) error { return f.log("ValidateProposal %d", id) }
func (f *fakeEngine) RejectProposal(id int64, reason string) error {
	return f.log("RejectProposal %d %s", id, reason)
}
func (f *fakeEngine) StartAudit(id int64) error      { return f.log("StartAudit %d", id) }
func (f *fakeEngine) StartSelection(id int64) error  { return f.log("StartSelection %d", id) }
func (f *fakeEngine) RetryAudit(id int64) error      { return f.log("RetryAudit %d", id) }
func (f *fakeEngine) AbandonAudit(id int64) error    { return f.log("AbandonAudit %d", id) }
func (f *fakeEngine) Retry(id int64) error           { return f.log("Retry %d", id) }
func (f *fakeEngine) AllowCIFiles(id int64) error    { return f.log("AllowCIFiles %d", id) }
func (f *fakeEngine) RedoLaunchSheet(id int64) error { return f.log("RedoLaunchSheet %d", id) }
func (f *fakeEngine) SetMergeMethod(id int64, m string) error {
	return f.log("SetMergeMethod %d %s", id, m)
}
func (f *fakeEngine) MoveFirst(id int64) error { return f.log("MoveFirst %d", id) }
func (f *fakeEngine) MoveBefore(id, before int64, step string) error {
	return f.log("MoveBefore %d %d %s", id, before, step)
}
func (f *fakeEngine) SendBack(id int64, c string) error        { return f.log("SendBack %d %s", id, c) }
func (f *fakeEngine) SetPaused(id int64, on bool) error        { return f.log("SetPaused %d %t", id, on) }
func (f *fakeEngine) Cancel(_ context.Context, id int64) error { return f.log("Cancel %d", id) }
func (f *fakeEngine) RequestChange(id int64, part, c string) error {
	return f.log("RequestChange %d %s %s", id, part, c)
}
func (f *fakeEngine) SetTicketAutonomous(id int64, mode string) error {
	return f.log("SetTicketAutonomous %d %s", id, mode)
}
func (f *fakeEngine) SetProjectAutonomous(id int64, on bool) error {
	return f.log("SetProjectAutonomous %d %t", id, on)
}
func (f *fakeEngine) TestSubscription(context.Context, int64) (runner.Result, error) {
	return f.test, f.testErr
}
func (f *fakeEngine) PiecesDir(id int64) string {
	return filepath.Join(f.data, "pieces", strconv.FormatInt(id, 10))
}

func app(t *testing.T) (http.Handler, *store.Store, *fakeEngine, string) {
	t.Helper()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	fe := &fakeEngine{data: data}
	clone := func(_ context.Context, url, dir string) (string, error) {
		if strings.Contains(url, "mauvais") {
			return "", errors.New("dépôt introuvable")
		}
		return "main", os.MkdirAll(dir, 0o755)
	}
	return web.New(web.Deps{Store: s, Engine: fe, DataDir: data, Clone: clone}), s, fe, data
}

func do(h http.Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Host = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestProjectAndTicketFlow(t *testing.T) {
	t.Parallel()
	h, s, fe, data := app(t)
	if rec := do(h, "POST", "/projets", url.Values{"name": {"boutique"}, "remote_url": {"git@github.com:x/boutique.git"}}); rec.Code != 303 || rec.Header().Get("Location") != "/projets/1" {
		t.Fatal(rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(data, "repos", "boutique")); err != nil {
		t.Fatal("clone absent de repos/boutique")
	}
	if p, _ := s.Project(1); p.DefaultBranch != "main" || p.RemoteURL != "git@github.com:x/boutique.git" {
		t.Fatalf("%+v", p)
	}
	rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"<b>Filtre</b>"}, "description": {"desc"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/projets/1?fait=creer&ticket=1" {
		t.Fatal(rec.Code, rec.Header())
	}
	landed := do(h, "GET", rec.Header().Get("Location"), nil).Body.String()
	for _, want := range []string{`href="/tickets/1?de=kanban"`, `Ticket créé</b>#1 · &lt;b&gt;Filtre&lt;/b&gt;</div><a href="/tickets/1">Voir la fiche</a>`} {
		if !strings.Contains(landed, want) {
			t.Fatal("absent après la création :", want, landed)
		}
	}
	if home := do(h, "GET", "/projets", nil).Body.String(); !strings.Contains(home, "boutique") || !strings.Contains(home, `href="/projets/1"`) {
		t.Fatal(home)
	}
	if board := do(h, "GET", "/projets/1", nil).Body.String(); !strings.Contains(board, `href="/tickets/1?de=kanban"`) {
		t.Fatal(board)
	}
	body := do(h, "GET", "/tickets/1", nil).Body.String()
	if !strings.Contains(body, "&lt;b&gt;Filtre&lt;/b&gt;") || strings.Contains(body, "<b>Filtre</b>") {
		t.Fatal("titre non échappé")
	}
	if strings.Contains(body, "Démarrer") {
		t.Fatal("le bouton Démarrer ne doit plus exister : un ticket part tout seul")
	}
	if rec := do(h, "POST", "/tickets/1/demarrer", nil); rec.Code != 404 && rec.Code != 405 {
		t.Fatal("route de démarrage encore servie :", rec.Code)
	}
	_ = fe
}

func TestCreatingTicketWakesEngine(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	s.CreateProject("p", "u", "main")
	do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"t"}, "description": {"d"}})
	if !slices.Contains(fe.got(), "Wake") {
		t.Fatal("moteur non réveillé")
	}
}

func TestWorkflowActionsReachEngine(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateTicket(p.ID, "feature", "t", "d")
	cases := []struct {
		path string
		form url.Values
		call string
		to   string
	}{
		{"/tickets/1/repondre", url.Values{"answer": {" oui "}}, "Answer 1 oui", "/tickets/1"},
		{"/tickets/1/valider", nil, "Validate 1", "/tickets/1"},
		{"/tickets/1/modifier", url.Values{"part": {"spec"}, "comment": {"plus court"}}, "RequestChange 1 spec plus court", "/tickets/1"},
		{"/tickets/1/renvoyer", url.Values{"comment": {"total faux"}}, "SendBack 1 total faux", "/tickets/1"},
		{"/tickets/1/relancer", nil, "Retry 1", "/tickets/1"},
		{"/tickets/1/pause", url.Values{"on": {"1"}}, "SetPaused 1 true", "/tickets/1"},
		{"/tickets/1/pause", url.Values{"on": {"0"}}, "SetPaused 1 false", "/tickets/1"},
		{"/tickets/1/autonome", url.Values{"mode": {"oui"}}, "SetTicketAutonomous 1 oui", "/tickets/1"},
		{"/tickets/1/premier", nil, "MoveFirst 1", "/tickets/1"},
		{"/tickets/1/annuler", nil, "Cancel 1", "/"},
		{"/projets/1/autonome", url.Values{"on": {"1"}}, "SetProjectAutonomous 1 true", "/projets/1"},
		{"/projets/1/autonome", url.Values{"on": {"0"}}, "SetProjectAutonomous 1 false", "/projets/1"},
	}
	for _, c := range cases {
		fe.reset()
		rec := do(h, "POST", c.path, c.form)
		if rec.Code != 303 || rec.Header().Get("Location") != c.to {
			t.Errorf("%s: %d vers %q", c.path, rec.Code, rec.Header().Get("Location"))
		}
		if !slices.Equal(fe.got(), []string{c.call}) {
			t.Errorf("%s: %q", c.path, fe.got())
		}
	}
}

func TestRefusedActionsAndLimits(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateTicket(p.ID, "feature", "t", "d")
	fe.next = workflow.ErrNotWaiting
	if rec := do(h, "POST", "/tickets/1/valider", nil); rec.Code != 422 || !strings.Contains(rec.Body.String(), "pas en attente") {
		t.Fatal(rec.Code)
	}
	fe.next = fmt.Errorf("%w : ce ticket n'a pas de design", workflow.ErrBadPart)
	if rec := do(h, "POST", "/tickets/1/modifier", url.Values{"part": {"design"}, "comment": {"c"}}); rec.Code != 422 || !strings.Contains(rec.Body.String(), "pas de design") {
		t.Fatal(rec.Code)
	}
	fe.next = store.ErrNotFound
	if rec := do(h, "POST", "/tickets/1/valider", nil); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
	fe.next = nil
	big := strings.Repeat("x", 10_001)
	for _, c := range []struct {
		path string
		form url.Values
	}{
		{"/tickets/1/repondre", url.Values{"answer": {big}}}, {"/tickets/1/repondre", url.Values{"answer": {"  "}}},
		{"/tickets/1/modifier", url.Values{"part": {"spec"}, "comment": {big}}}, {"/tickets/1/modifier", url.Values{"part": {"spec"}, "comment": {" "}}},
		{"/tickets/1/renvoyer", url.Values{"comment": {""}}},
		{"/tickets/1/autonome", url.Values{"mode": {"peut-être"}}},
		{"/tickets/1/pause", url.Values{"on": {"oui"}}},
		{"/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"t"}, "description": {strings.Repeat("x", 20_001)}}},
	} {
		fe.reset()
		if rec := do(h, "POST", c.path, c.form); rec.Code != 422 || len(fe.got()) != 0 {
			t.Errorf("%s %v: %d %q", c.path, c.form.Encode()[:min(30, len(c.form.Encode()))], rec.Code, fe.got())
		}
	}
	for _, path := range []string{"/tickets/999/valider", "/tickets/abc/valider", "/projets/999/tickets"} {
		if rec := do(h, "POST", path, url.Values{"kind": {"bug"}, "title": {"t"}}); rec.Code != 404 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	// Un ticket annulé n'est plus consultable.
	s.UpdateTicket(1, func(x *store.Ticket) { x.Archived = true })
	if rec := do(h, "GET", "/tickets/1", nil); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestPiecesAreServedSafely(t *testing.T) {
	t.Parallel()
	h, s, fe, data := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateTicket(p.ID, "feature", "t", "d")
	dir := fe.PiecesDir(1)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "maquette.html"), []byte("<script>x</script>"), 0o644)
	os.WriteFile(filepath.Join(data, "secret.txt"), []byte("non"), 0o644)
	rec := do(h, "GET", "/tickets/1/pieces/maquette.html", nil)
	// Une maquette écrite par un agent ne doit pas pouvoir agir sur Newton.
	if rec.Code != 200 || rec.Header().Get("Content-Security-Policy") != "sandbox allow-scripts" || !strings.Contains(rec.Body.String(), "<script>x</script>") {
		t.Fatal(rec.Code, rec.Header())
	}
	for _, f := range []string{"..%2F..%2Fsecret.txt", "%2E%2E%2F%2E%2E%2Fsecret.txt", "absent.png", ".cache"} {
		if rec := do(h, "GET", "/tickets/1/pieces/"+f, nil); rec.Code == 200 || strings.Contains(rec.Body.String(), "non") {
			t.Errorf("%s: %d", f, rec.Code)
		}
	}
}

func TestNoFraming(t *testing.T) {
	t.Parallel()
	h, _, _, _ := app(t)
	if rec := do(h, "GET", "/", nil); rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatal("X-Frame-Options absent")
	}
}

func TestAddProjectCloneFailure(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	rec := do(h, "POST", "/projets", url.Values{"name": {"x"}, "remote_url": {"mauvais"}})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "dépôt introuvable") {
		t.Fatal(rec.Code)
	}
	if ps, _ := s.Projects(); len(ps) != 0 {
		t.Fatal("projet créé malgré l'échec")
	}
}

func TestInvalidInputs(t *testing.T) {
	t.Parallel()
	h, _, _, data := app(t)
	do(h, "POST", "/projets", url.Values{"name": {"p"}, "remote_url": {"u"}})
	for _, c := range []struct {
		path string
		form url.Values
	}{
		{"/projets", url.Values{"name": {"../evasion"}, "remote_url": {"u"}}},
		{"/projets", url.Values{"name": {""}, "remote_url": {"u"}}},
		{"/projets", url.Values{"name": {"ok"}, "remote_url": {""}}},
		{"/projets", url.Values{"name": {"p"}, "remote_url": {"u"}}}, // nom déjà pris
		{"/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"  "}, "description": {"d"}}},
		{"/projets/1/tickets", url.Values{"kind": {"tache"}, "title": {"t"}, "description": {"d"}}},
		{"/reglages/abonnements", url.Values{"name": {"a"}, "token": {""}}},
		{"/reglages/abonnements", url.Values{"name": {" "}, "token": {"tok"}}},
	} {
		if rec := do(h, "POST", c.path, c.form); rec.Code != 422 {
			t.Errorf("%s %v: %d", c.path, c.form, rec.Code)
		}
	}
	// Le nom déjà pris ne doit pas avoir détruit le clone du projet existant.
	if _, err := os.Stat(filepath.Join(data, "repos", "p")); err != nil {
		t.Fatal("le clone du projet existant a disparu")
	}
	for _, path := range []string{"/tickets/999", "/tickets/abc", "/tickets/999/etat"} {
		if rec := do(h, "GET", path, nil); rec.Code != 404 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}

func TestSettingsNeverShowsToken(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	if rec := do(h, "POST", "/reglages/abonnements", url.Values{"name": {"perso"}, "token": {" sk-secret-123\n"}, "expires": {day(100)}}); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
	if sub, _ := s.Subscription(1); sub.Token != "sk-secret-123" {
		t.Fatalf("token enregistré avec ses blancs : %q", sub.Token)
	}
	s.UpdateQuota(1, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.05, SevenDayUtil: 0.02})
	body := do(h, "GET", "/reglages", nil).Body.String()
	if strings.Contains(body, "sk-secret-123") {
		t.Fatal("token affiché")
	}
	if !strings.Contains(body, "perso") || !strings.Contains(body, "5 %") || !strings.Contains(body, "2 %") {
		t.Fatal(body)
	}
	fe.test = runner.Result{IsError: true, Text: "Not logged in · Please run /login"}
	if b := do(h, "POST", "/reglages/abonnements/1/tester", nil).Body.String(); !strings.Contains(b, "Not logged in") || strings.Contains(b, "sk-secret-123") {
		t.Fatal(b)
	}
	fe.test, fe.testErr = runner.Result{}, errors.New("exécutable introuvable")
	if b := do(h, "POST", "/reglages/abonnements/1/tester", nil).Body.String(); !strings.Contains(b, "exécutable introuvable") {
		t.Fatal(b)
	}
	fe.test, fe.testErr = runner.Result{Text: "OK"}, nil
	if b := do(h, "POST", "/reglages/abonnements/1/tester", nil).Body.String(); !strings.Contains(b, "Abonnement fonctionnel") {
		t.Fatal(b)
	}
}

func TestStaticFiles(t *testing.T) {
	t.Parallel()
	h, _, _, _ := app(t)
	for _, f := range []string{"/static/newton.css", "/static/newton.js"} {
		if rec := do(h, "GET", f, nil); rec.Code != 200 || rec.Body.Len() == 0 {
			t.Errorf("%s: %d", f, rec.Code)
		}
	}
}

// Une page web ouverte ailleurs ne doit pas pouvoir piloter Newton.
func TestRejectsCrossSitePost(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	req := httptest.NewRequest("POST", "/reglages/abonnements", strings.NewReader(url.Values{"name": {"x"}, "token": {"t"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://exemple.invalid")
	req.Host = "127.0.0.1:7777"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatal(rec.Code)
	}
	if subs, _ := s.Subscriptions(); len(subs) != 0 {
		t.Fatal("abonnement créé par une requête intersite")
	}
}

// Un nom de domaine qui pointe vers 127.0.0.1 ne doit pas donner accès à Newton.
func TestRejectsForeignHost(t *testing.T) {
	t.Parallel()
	h, _, _, _ := app(t)
	for host, want := range map[string]int{"127.0.0.1:7777": 200, "localhost:7777": 200, "[::1]:7777": 200, "exemple.invalid": 403, "exemple.invalid:7777": 403} {
		req := httptest.NewRequest("GET", "/reglages", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: %d", host, rec.Code)
		}
	}
}

func TestSettingsShowsDocker(t *testing.T) {
	t.Parallel()
	h, _, _, _ := app(t)
	b := do(h, "GET", "/reglages", nil).Body.String()
	if !strings.Contains(b, "Docker réservé aux agents") || !strings.Contains(b, "scripts/docker-agents.sh install") {
		t.Fatal("état du Docker réservé absent")
	}
}

func TestBarShowsUpdate(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s, _ := storetest.Open(filepath.Join(data, "newton.db"))
	t.Cleanup(func() { s.Close() })
	newer := ""
	h := web.New(web.Deps{Store: s, Engine: &fakeEngine{data: data}, DataDir: data, Version: "1234567abcdef",
		Update: func() string { return newer }})
	if b := do(h, "GET", "/projets", nil).Body.String(); strings.Contains(b, "nouvelle version") {
		t.Fatal("avis sans nouvelle version")
	}
	newer = "89abcdef0123"
	if b := do(h, "GET", "/projets", nil).Body.String(); !strings.Contains(b, "nouvelle version") || !strings.Contains(b, `href="/reglages#version"`) {
		t.Fatal("avis absent de la barre")
	}
	b := html.UnescapeString(do(h, "GET", "/reglages", nil).Body.String())
	for _, want := range []string{"1234567", "89abcde", "git pull && make build", `id="version"`} {
		if !strings.Contains(b, want) {
			t.Errorf("%q absent des réglages", want)
		}
	}
}
