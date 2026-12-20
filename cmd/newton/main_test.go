package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"newton/internal/config"
	"newton/internal/store"
)

func buildFake(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fakeclaude")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/fakeclaude").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	return bin
}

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

// serve démarre Newton et renvoie son adresse. L'arrêt est attendu en fin de test.
func serve(t *testing.T, cfg config.Config) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() { done <- run(ctx, cfg, ready) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Newton ne s'est pas arrêté")
		}
	})
	select {
	case addr := <-ready:
		return "http://" + addr
	case err := <-done:
		t.Fatal("démarrage :", err)
	case <-time.After(5 * time.Second):
		t.Fatal("Newton n'a pas démarré")
	}
	return ""
}

func get(t *testing.T, u string) string {
	t.Helper()
	r, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func TestEndToEndWithFakeClaude(t *testing.T) {
	data := t.TempDir()
	script, _ := filepath.Abs("../../internal/runner/testdata/ok.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script)
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t)})
	post := func(path string, v url.Values) {
		t.Helper()
		r, err := http.PostForm(base+path, v)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("%s: %d", path, r.StatusCode)
		}
	}
	post("/reglages/abonnements", url.Values{"name": {"perso"}, "token": {"tok"}})
	post("/projets", url.Values{"name": {"boutique"}, "remote_url": {remote(t)}})
	post("/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	post("/tickets/1/demarrer", nil)
	deadline := time.Now().Add(10 * time.Second)
	for {
		b := get(t, base+"/tickets/1/etat")
		if strings.Contains(b, `"state":"done"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("état final : %s", b)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if b := get(t, base+"/tickets/1"); !strings.Contains(b, "## Besoin") {
		t.Fatal("spec absente de la fiche")
	}
	if fi, err := os.Stat(data); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatal("dossier de données :", fi.Mode(), err)
	}
	if b := get(t, base+"/reglages"); !strings.Contains(b, "5 %") {
		t.Fatal("quota non enregistré après l'exécution")
	}
}

// Review Focus 2 : Newton redémarré pendant une exécution.
func TestRecoverAtBoot(t *testing.T) {
	data := t.TempDir()
	s, _ := store.Open(filepath.Join(data, "newton.db"))
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	s.Claim(tk.ID, "idle")
	s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	s.Close()
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: "claude"})
	if b := get(t, base+"/tickets/1/etat"); !strings.Contains(b, `"state":"failed"`) {
		t.Fatal(b)
	}
	if b := get(t, base+"/tickets/1"); !strings.Contains(b, "interrompu par un redémarrage de Newton") || !strings.Contains(b, "Démarrer") {
		t.Fatal("fiche sans message d'interruption ou sans bouton de relance")
	}
}

func TestRunFailsOnBusyAddress(t *testing.T) {
	base := serve(t, config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: "claude"})
	err := run(context.Background(), config.Config{DataDir: t.TempDir(), Addr: strings.TrimPrefix(base, "http://"), ClaudeBin: "claude"}, make(chan string, 1))
	if err == nil {
		t.Fatal("erreur attendue quand l'adresse est déjà prise")
	}
}

// L'arrêt de Newton doit arrêter l'agent en cours et laisser le ticket relançable.
func TestShutdownStopsRunningAgent(t *testing.T) {
	data, rec := t.TempDir(), filepath.Join(t.TempDir(), "rec.json")
	t.Setenv("FAKECLAUDE_SLEEP_MS", "60000")
	t.Setenv("FAKECLAUDE_RECORD", rec)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, done := make(chan string, 1), make(chan error, 1)
	go func() {
		done <- run(ctx, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t)}, ready)
	}()
	base := "http://" + <-ready
	for _, f := range []struct {
		path string
		v    url.Values
	}{
		{"/reglages/abonnements", url.Values{"name": {"perso"}, "token": {"tok"}}},
		{"/projets", url.Values{"name": {"boutique"}, "remote_url": {remote(t)}}},
		{"/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}}},
		{"/tickets/1/demarrer", nil},
	} {
		r, err := http.PostForm(base+f.path, f.v)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
	var got struct{ Pid int }
	deadline := time.Now().Add(10 * time.Second)
	for got.Pid == 0 {
		if b, err := os.ReadFile(rec); err == nil {
			json.Unmarshal(b, &got)
		}
		if time.Now().After(deadline) {
			t.Fatal("l'agent n'a pas démarré")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Newton ne s'est pas arrêté")
	}
	if err := syscall.Kill(got.Pid, 0); err == nil {
		syscall.Kill(got.Pid, syscall.SIGKILL)
		t.Fatal("l'agent tourne encore après l'arrêt de Newton")
	}
	s, err := store.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, _ := s.Ticket(1)
	if tk.State != "failed" || !strings.Contains(tk.Error, "arrêt de Newton") {
		t.Fatalf("%+v", tk)
	}
	if runs, _ := s.RunsByTicket(1); len(runs) != 1 || runs[0].Status != "failed" {
		t.Fatalf("%+v", runs)
	}
}
