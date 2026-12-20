package web_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/web"
)

type fakeEngine struct {
	started, answered chan int64
	answers           chan string
	test              runner.Result
	testErr           error
}

func (f *fakeEngine) Start(_ context.Context, id int64) error { f.started <- id; return nil }
func (f *fakeEngine) Answer(_ context.Context, id int64, a string) error {
	f.answers <- a
	f.answered <- id
	return nil
}
func (f *fakeEngine) TestSubscription(context.Context, int64) (runner.Result, error) {
	return f.test, f.testErr
}

func app(t *testing.T) (http.Handler, *store.Store, *fakeEngine, string) {
	t.Helper()
	data := t.TempDir()
	s, err := store.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	fe := &fakeEngine{started: make(chan int64, 1), answered: make(chan int64, 1), answers: make(chan string, 1)}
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
	h, s, fe, data := app(t)
	if rec := do(h, "POST", "/projets", url.Values{"name": {"boutique"}, "remote_url": {"git@github.com:x/boutique.git"}}); rec.Code != 303 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(data, "repos", "boutique")); err != nil {
		t.Fatal("clone absent de repos/boutique")
	}
	if p, _ := s.Project(1); p.DefaultBranch != "main" || p.RemoteURL != "git@github.com:x/boutique.git" {
		t.Fatalf("%+v", p)
	}
	rec := do(h, "POST", "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"<b>Filtre</b>"}, "description": {"desc"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/tickets/1" {
		t.Fatal(rec.Code, rec.Header())
	}
	if home := do(h, "GET", "/", nil).Body.String(); !strings.Contains(home, "boutique") || !strings.Contains(home, "/tickets/1") {
		t.Fatal(home)
	}
	s.PutSection(1, "spec", "## Besoin\nFiltrer.")
	body := do(h, "GET", "/tickets/1", nil).Body.String()
	if !strings.Contains(body, "&lt;b&gt;Filtre&lt;/b&gt;") || strings.Contains(body, "<b>Filtre</b>") {
		t.Fatal("titre non échappé")
	}
	if !strings.Contains(body, "## Besoin") || !strings.Contains(body, "Démarrer") {
		t.Fatal(body)
	}
	if rec := do(h, "POST", "/tickets/1/demarrer", nil); rec.Code != 303 {
		t.Fatal(rec.Code)
	}
	select {
	case id := <-fe.started:
		if id != 1 {
			t.Fatal(id)
		}
	case <-time.After(time.Second):
		t.Fatal("moteur non appelé")
	}
	if got := do(h, "GET", "/tickets/1/etat", nil).Body.String(); strings.TrimSpace(got) != `{"step":"backlog","state":"idle"}` {
		t.Fatal(got)
	}
}

func TestAddProjectCloneFailure(t *testing.T) {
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
	if rec := do(h, "POST", "/projets/999/tickets", url.Values{"kind": {"bug"}, "title": {"t"}, "description": {"d"}}); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
}

func TestSettingsNeverShowsToken(t *testing.T) {
	h, s, fe, _ := app(t)
	if rec := do(h, "POST", "/reglages/abonnements", url.Values{"name": {"perso"}, "token": {" sk-secret-123\n"}}); rec.Code != 303 {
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

func TestQuestionForm(t *testing.T) {
	h, s, fe, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	s.AskQuestion(tk.ID, r.ID, "15 minutes ?")
	s.SetTicket(tk.ID, "specification", "question", "b", "")
	if body := do(h, "GET", "/tickets/1", nil).Body.String(); !strings.Contains(body, "15 minutes ?") || strings.Contains(body, "Démarrer") {
		t.Fatal(body)
	}
	if rec := do(h, "POST", "/tickets/1/repondre", url.Values{"answer": {"  "}}); rec.Code != 422 {
		t.Fatal("réponse vide acceptée :", rec.Code)
	}
	do(h, "POST", "/tickets/1/repondre", url.Values{"answer": {"oui"}})
	select {
	case a := <-fe.answers:
		if a != "oui" {
			t.Fatal(a)
		}
	case <-time.After(time.Second):
		t.Fatal("moteur non appelé")
	}
}

func TestTicketPageShowsErrorAndRuns(t *testing.T) {
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	s.FinishRun(r.ID, "failed", store.RunOutcome{DurationMS: 65000, InputTokens: 1000, OutputTokens: 234, CostUSD: 0.1234})
	s.SetTicket(tk.ID, "specification", "failed", "b", "Not logged in · Please run /login")
	body := do(h, "GET", "/tickets/1", nil).Body.String()
	for _, want := range []string{"Not logged in", "Démarrer", "analyste", "opus", "1 min 05 s", "0,12 $"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent de la fiche", want)
		}
	}
}

func TestStaticFiles(t *testing.T) {
	h, _, _, _ := app(t)
	for _, f := range []string{"/static/newton.css", "/static/newton.js"} {
		if rec := do(h, "GET", f, nil); rec.Code != 200 || rec.Body.Len() == 0 {
			t.Errorf("%s: %d", f, rec.Code)
		}
	}
}

// Une page web ouverte ailleurs ne doit pas pouvoir piloter Newton.
func TestRejectsCrossSitePost(t *testing.T) {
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
	h, _, _, _ := app(t)
	for host, want := range map[string]int{"127.0.0.1:7777": 200, "localhost:7777": 200, "[::1]:7777": 200, "exemple.invalid": 403, "exemple.invalid:7777": 403} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: %d", host, rec.Code)
		}
	}
}
