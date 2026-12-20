package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"newton/internal/engine"
	"newton/internal/gitops"
	"newton/internal/runner"
	"newton/internal/store"
)

// remote crée un dépôt nu avec un commit sur main et renvoie son chemin.
func remote(t *testing.T) string {
	t.Helper()
	src, bare := t.TempDir(), filepath.Join(t.TempDir(), "remote.git")
	run := func(dir string, args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	run(src, "init", "-b", "main")
	os.WriteFile(filepath.Join(src, "README.md"), []byte("x"), 0o644)
	run(src, "add", ".")
	run(src, "commit", "-m", "init")
	run(src, "clone", "--bare", src, bare)
	return bare
}

type fixture struct {
	e     *engine.Engine
	s     *store.Store
	data  string
	mu    sync.Mutex
	calls []runner.Spec
	next  []runner.Result
}

func setup(t *testing.T, results ...runner.Result) (*fixture, store.Ticket) {
	t.Helper()
	data := t.TempDir()
	s, err := store.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := &fixture{s: s, data: data, next: results}
	f.e = engine.New(engine.Deps{Store: s, DataDir: data, ClaudeBin: "claude", Run: func(_ context.Context, sp runner.Spec) (runner.Result, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, sp)
		r := f.next[0]
		f.next = f.next[1:]
		return r, nil
	}})
	if _, err := gitops.Clone(context.Background(), remote(t), filepath.Join(data, "repos", "boutique")); err != nil {
		t.Fatal(err)
	}
	p, _ := s.CreateProject("boutique", "inutile", "main")
	s.CreateSubscription("perso", "tok")
	tk, _ := s.CreateTicket(p.ID, "feature", "Filtre par date", "Filtrer les commandes")
	return f, tk
}

func done(section string) runner.Result {
	return runner.Result{SessionID: "s1", DurationMS: 5672, CostUSD: 0.0027,
		Usage:      runner.Usage{Input: 4, Output: 115, CacheRead: 34968, CacheCreation: 11308},
		Quota:      &runner.Quota{Status: "allowed", FiveHour: runner.Window{Utilization: 0.05, ResetsAt: 1797810000}},
		Structured: json.RawMessage(`{"status":"done","section":` + strconv.Quote(section) + `}`)}
}

func TestStartWritesSpec(t *testing.T) {
	f, tk := setup(t, done("## Besoin\nFiltrer."))
	if err := f.e.Start(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := f.s.Ticket(tk.ID)
	if got.Step != "specification" || got.State != "done" || got.Branch != "newton/1-filtre-par-date" {
		t.Fatalf("%+v", got)
	}
	if m, _ := f.s.Sections(tk.ID); m["spec"] != "## Besoin\nFiltrer." {
		t.Fatalf("%v", m)
	}
	sp := f.calls[0]
	if sp.Model != "fable" || sp.Schema != engine.AnalystSchema || sp.Token != "tok" || sp.Resume != "" || sp.Binary != "claude" {
		t.Fatalf("%+v", sp)
	}
	if sp.ConfigDir != filepath.Join(f.data, "subs", "1") || sp.WorkDir != filepath.Join(f.data, "worktrees", "boutique", "1") {
		t.Fatalf("%+v", sp)
	}
	if _, err := os.Stat(filepath.Join(sp.WorkDir, "README.md")); err != nil {
		t.Fatal("worktree absent")
	}
	if fi, _ := os.Stat(sp.ConfigDir); fi == nil || fi.Mode().Perm() != 0o700 {
		t.Fatal("dossier d'abonnement")
	}
	if !strings.Contains(sp.Prompt, "Filtre par date") || !strings.Contains(sp.Prompt, "Filtrer les commandes") || !strings.Contains(sp.Prompt, "feature") {
		t.Fatal(sp.Prompt)
	}
	if !strings.Contains(sp.SystemPrompt, "Tu es l'Analyste") || len(sp.Tools) == 0 {
		t.Fatalf("consignes ou outils absents : %+v", sp.Tools)
	}
	runs, _ := f.s.RunsByTicket(tk.ID)
	if len(runs) != 1 || runs[0].Status != "done" || runs[0].Agent != "analyste" || runs[0].OutputTokens != 115 || runs[0].CostUSD != 0.0027 || runs[0].SessionID != "s1" {
		t.Fatalf("%+v", runs)
	}
	if sub, _ := f.s.Subscription(1); sub.FiveHourUtil != 0.05 || sub.QuotaStatus != "allowed" {
		t.Fatalf("%+v", sub)
	}
}

func TestStartBugUsesOpus(t *testing.T) {
	f, _ := setup(t, done("x"))
	bug, _ := f.s.CreateTicket(1, "bug", "Total faux", "d")
	f.e.Start(context.Background(), bug.ID)
	if f.calls[0].Model != "opus" {
		t.Fatal(f.calls[0].Model)
	}
}

// Review Focus 4 : double clic sur « Démarrer ».
func TestStartConcurrentOnlyOneRun(t *testing.T) {
	f, tk := setup(t, done("x"))
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- f.e.Start(context.Background(), tk.ID) }()
	}
	a, b := <-errs, <-errs
	if len(f.calls) != 1 {
		t.Fatalf("%d exécutions", len(f.calls))
	}
	if errors.Is(a, engine.ErrBusy) == errors.Is(b, engine.ErrBusy) {
		t.Fatal(a, b)
	}
}

// Review Focus 3 : résultat d'agent absent ou invalide.
func TestStartInvalidOutput(t *testing.T) {
	for _, raw := range []string{``, `{"status":"done","section":"  "}`, `{"status":"autre"}`, `{"status":"question"}`, `pas du json`} {
		f, tk := setup(t, runner.Result{SessionID: "s", Structured: json.RawMessage(raw)})
		f.e.Start(context.Background(), tk.ID)
		got, _ := f.s.Ticket(tk.ID)
		if got.State != "failed" || !strings.Contains(got.Error, "résultat de l'agent invalide") {
			t.Errorf("%q: %+v", raw, got)
		}
		if m, _ := f.s.Sections(tk.ID); len(m) != 0 {
			t.Errorf("%q: fiche écrite", raw)
		}
		if runs, _ := f.s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].Status != "failed" {
			t.Errorf("%q: %+v", raw, runs)
		}
	}
}

// Review Focus 1 : token invalide ou expiré.
func TestStartAgentError(t *testing.T) {
	f, tk := setup(t, runner.Result{IsError: true, Text: "Not logged in · Please run /login"})
	f.e.Start(context.Background(), tk.ID)
	got, _ := f.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "Not logged in") {
		t.Fatalf("%+v", got)
	}
	if ok, _ := f.s.Claim(tk.ID, "idle", "failed"); !ok {
		t.Fatal("ticket non relançable")
	}
}

func TestStartRunnerError(t *testing.T) {
	data := t.TempDir()
	s, _ := store.Open(filepath.Join(data, "newton.db"))
	defer s.Close()
	gitops.Clone(context.Background(), remote(t), filepath.Join(data, "repos", "p"))
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	e := engine.New(engine.Deps{Store: s, DataDir: data, Run: func(context.Context, runner.Spec) (runner.Result, error) {
		return runner.Result{}, runner.ErrTimeout
	}})
	e.Start(context.Background(), tk.ID)
	got, _ := s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "durée maximale") {
		t.Fatalf("%+v", got)
	}
	if runs, _ := s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].Status != "failed" {
		t.Fatalf("%+v", runs)
	}
}

func TestStartWithoutSubscription(t *testing.T) {
	data := t.TempDir()
	s, _ := store.Open(filepath.Join(data, "newton.db"))
	defer s.Close()
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	e := engine.New(engine.Deps{Store: s, DataDir: data, Run: func(context.Context, runner.Spec) (runner.Result, error) {
		t.Fatal("ne doit pas lancer")
		return runner.Result{}, nil
	}})
	e.Start(context.Background(), tk.ID)
	if got, _ := s.Ticket(tk.ID); got.State != "failed" || got.Error != "aucun abonnement configuré" {
		t.Fatalf("%+v", got)
	}
}

func TestStartMissingClone(t *testing.T) {
	data := t.TempDir()
	s, _ := store.Open(filepath.Join(data, "newton.db"))
	defer s.Close()
	p, _ := s.CreateProject("fantome", "u", "main")
	s.CreateSubscription("a", "tok")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	e := engine.New(engine.Deps{Store: s, DataDir: data, Run: func(context.Context, runner.Spec) (runner.Result, error) {
		t.Fatal("ne doit pas lancer")
		return runner.Result{}, nil
	}})
	e.Start(context.Background(), tk.ID)
	if got, _ := s.Ticket(tk.ID); got.State != "failed" || got.Error == "" {
		t.Fatalf("%+v", got)
	}
}

func TestQuestionThenAnswer(t *testing.T) {
	q := runner.Result{SessionID: "s1", Structured: json.RawMessage(`{"status":"question","question":"15 minutes ?"}`)}
	f, tk := setup(t, q, done("## Besoin\nOK"))
	f.e.Start(context.Background(), tk.ID)
	if got, _ := f.s.Ticket(tk.ID); got.State != "question" {
		t.Fatal(got.State)
	}
	if oq, ok, _ := f.s.OpenQuestion(tk.ID); !ok || oq.Text != "15 minutes ?" {
		t.Fatalf("%+v", oq)
	}
	if err := f.e.Answer(context.Background(), tk.ID, "oui, 15 minutes"); err != nil {
		t.Fatal(err)
	}
	sp := f.calls[1]
	if sp.Resume != "s1" || sp.Prompt != "oui, 15 minutes" || sp.ConfigDir != f.calls[0].ConfigDir || sp.Model != "fable" ||
		sp.WorkDir != f.calls[0].WorkDir || sp.Schema != engine.AnalystSchema {
		t.Fatalf("%+v", sp)
	}
	if got, _ := f.s.Ticket(tk.ID); got.State != "done" {
		t.Fatal(got.State)
	}
	if m, _ := f.s.Sections(tk.ID); m["spec"] != "## Besoin\nOK" {
		t.Fatalf("%v", m)
	}
	if _, ok, _ := f.s.OpenQuestion(tk.ID); ok {
		t.Fatal("question encore ouverte")
	}
	if runs, _ := f.s.RunsByTicket(tk.ID); len(runs) != 2 || runs[0].Status != "question" || runs[1].Status != "done" {
		t.Fatalf("%+v", runs)
	}
	if err := f.e.Answer(context.Background(), tk.ID, "encore"); !errors.Is(err, engine.ErrBusy) {
		t.Fatal(err)
	}
}

func TestRecover(t *testing.T) {
	f, tk := setup(t)
	f.s.Claim(tk.ID, "idle")
	f.s.StartRun(tk.ID, 1, "analyste", "fable")
	if err := f.e.Recover(); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.Ticket(tk.ID); got.State != "failed" {
		t.Fatal(got.State)
	}
}

func TestSubscriptionTrial(t *testing.T) {
	f, _ := setup(t, runner.Result{Text: "OK", Quota: &runner.Quota{Status: "allowed", SevenDay: runner.Window{Utilization: 0.4, ResetsAt: 1798308000}}})
	r, err := f.e.TestSubscription(context.Background(), 1)
	if err != nil || r.Text != "OK" {
		t.Fatal(r, err)
	}
	sp := f.calls[0]
	if sp.Model != "haiku" || sp.Prompt != "Réponds seulement OK" || sp.Schema != "" || len(sp.Tools) != 0 || sp.Token != "tok" ||
		sp.ConfigDir != filepath.Join(f.data, "subs", "1") {
		t.Fatalf("%+v", sp)
	}
	if strings.HasPrefix(sp.WorkDir, filepath.Join(f.data, "worktrees")) || sp.WorkDir == "" {
		t.Fatalf("dossier de travail : %s", sp.WorkDir)
	}
	if sub, _ := f.s.Subscription(1); sub.SevenDayUtil != 0.4 || sub.SevenDayResetsAt != 1798308000 {
		t.Fatalf("%+v", sub)
	}
	if _, err := f.e.TestSubscription(context.Background(), 99); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestBuildPrompt(t *testing.T) {
	p := engine.BuildPrompt(store.Project{Name: "boutique"}, store.Ticket{ID: 7, Kind: "bug", Title: "Total faux", Description: "La TVA est doublée."})
	for _, s := range []string{"boutique", "#7", "bug", "Total faux", "La TVA est doublée."} {
		if !strings.Contains(p, s) {
			t.Errorf("%q absent de la consigne", s)
		}
	}
}
