package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"newton/internal/config"
	"newton/internal/store/storetest"
	"newton/internal/update"
)

func postStatus(t *testing.T, base, path string, v url.Values) int {
	t.Helper()
	r, err := http.PostForm(base+path, v)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	return r.StatusCode
}

// En contrôle : les pages répondent, rien ne part et rien n'est accepté jusqu'à la confirmation.
func TestControlModeUntilConfirmed(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	cfg := config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t, "FAKECLAUDE_SCRIPT_DIR="+scripts(t)), Commit: "abc1234"}
	base, stop := start(t, cfg)
	setup(t, base)
	stop()
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(1, "feature", "Prêt", "d"); err != nil {
		t.Fatal(err)
	}
	st.Close()

	lines, lanceur := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, done := make(chan string, 1), make(chan error, 1)
	startMu.Lock()
	go func() { done <- runSupervised(ctx, cfg, ready, &supervision{control: true, lines: lines}) }()
	select {
	case addr := <-ready:
		base = "http://" + addr
	case <-time.After(10 * time.Second):
		startMu.Unlock()
		t.Fatal("Newton n'a pas démarré")
	}
	startMu.Unlock()

	var report update.ControlReport
	if err := json.Unmarshal([]byte(get(t, base+"/controle")), &report); err != nil {
		t.Fatal(err)
	}
	if report.Commit != "abc1234" || report.Schema != report.Expected || report.Schema == 0 || !report.Sound ||
		report.Projects != 1 || report.Tickets != 1 {
		t.Fatalf("%+v", report)
	}
	for _, page := range []string{"/projets", "/reglages", "/tickets/1", "/a-traiter"} {
		if r, err := http.Get(base + page); err != nil || r.StatusCode != 200 {
			t.Fatal(page, err)
		}
	}
	if code := postStatus(t, base, "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"Refusé"}, "description": {"d"}}); code != 503 {
		t.Fatal("POST pendant le contrôle :", code)
	}
	time.Sleep(500 * time.Millisecond)
	if err := json.Unmarshal([]byte(get(t, base+"/controle")), &report); err != nil || report.Tickets != 1 {
		t.Fatal("écriture pendant le contrôle", report.Tickets, err)
	}
	var state struct{ Step, State string }
	if err := json.Unmarshal([]byte(get(t, base+"/tickets/1/etat")), &state); err != nil || state.Step != "backlog" || state.State != "idle" {
		t.Fatal("un agent est parti pendant le contrôle", state, err)
	}

	io.WriteString(lanceur, "confirme\n")
	waitState(t, base, `"step":"specification","state":"validation"`)
	post(t, base, "/tickets/1/valider", nil)

	lanceur.Close() // le lanceur disparaît : Newton s'arrête
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Newton survit à son lanceur")
	}
}

// Une variable héritée d'un lanceur qui n'est pas le processus parent est ignorée et retirée.
func TestSupervisionNeedsTheParentPid(t *testing.T) {
	// Not parallel: the test changes the environment of the process.
	for _, c := range []struct {
		pid, control string
		super, ctrl  bool
	}{
		{"", "1", false, false},
		{strconv.Itoa(os.Getppid() + 1), "1", false, false},
		{strconv.Itoa(os.Getppid()), "", true, false},
		{strconv.Itoa(os.Getppid()), "1", true, true},
	} {
		t.Setenv(update.EnvLauncher, c.pid)
		t.Setenv(update.EnvControl, c.control)
		sup := supervisionFromEnv()
		if (sup != nil) != c.super || (sup != nil && sup.control != c.ctrl) {
			t.Fatal(c, sup)
		}
		if os.Getenv(update.EnvLauncher) != "" || os.Getenv(update.EnvControl) != "" {
			t.Fatal("variables non retirées")
		}
	}
}
