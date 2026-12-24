package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// Screenshots of a sheet carrying the idle wait warning, without waiting 20 minutes: the state is chosen by the test.
// Runs only when NEWTON_CAPTURES names the folder to write to.
func TestIdleWaitCapture(t *testing.T) {
	t.Parallel()
	dir := os.Getenv("NEWTON_CAPTURES")
	if dir == "" {
		t.Skip("capture sautée : NEWTON_CAPTURES n'est pas donné")
	}
	if testing.Short() {
		t.Skip("essai de navigateur sauté en mode court")
	}
	chrome := ""
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			chrome = path
			break
		}
	}
	if chrome == "" {
		t.Skip("Chrome absent")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	st, err := storetest.Open(data + "/newton.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := st.CreateProject("newton", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	st.SetLaunch(p.ID, "done", "", "")
	tk, err := st.CreateTicket(p.ID, "bug", "Le Testeur attend sans rien faire", "d")
	if err != nil {
		t.Fatal(err)
	}
	st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "recette", "running", "testeur" })

	stub := &schedStub{Engine: engine.New(engine.Deps{Store: st, DataDir: data})}
	srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: stub, DataDir: data, Version: "aaa"}))
	defer srv.Close()
	for _, c := range []struct {
		file    string
		ongoing bool
	}{{"attente-en-cours.png", true}, {"attente-reprise.png", false}} {
		stub.set(engine.SchedState{Capacity: 10, Free: 10, Agents: 1, MaxAgents: 5,
			Idle: []engine.IdleRun{{TicketID: tk.ID, For: 24 * time.Minute, Ongoing: c.ongoing}}})
		shot := filepath.Join(dir, c.file)
		os.Remove(shot)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		out, err := exec.CommandContext(ctx, chrome, "--headless=new", "--user-data-dir="+t.TempDir(), "--screenshot="+shot,
			"--window-size=1280,900", fmt.Sprintf("%s/tickets/%d", srv.URL, tk.ID)).CombinedOutput()
		cancel()
		if info, statErr := os.Stat(shot); statErr != nil || info.Size() == 0 {
			t.Fatalf("capture absente : %v %v %s", err, statErr, out)
		}
	}
}
