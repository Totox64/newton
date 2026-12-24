package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/update"
	"newton/internal/web"
)

// held is a pilot driven by the test.
type held struct {
	mu       sync.Mutex
	status   update.Status
	revision int64
}

func (h *held) set(s update.Status) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status = s
	h.revision++
}
func (h *held) Status() (update.Status, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.status, nil
}
func (h *held) Revision() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.revision
}
func (h *held) SetAuto(bool) error { return nil }
func (h *held) Request() error     { return nil }
func (h *held) Force(string) error { return nil }
func (h *held) Resume() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status.Suspended = false
	h.revision++
}

// The suspension banner appears, changes and goes away without reloading the page: tried in a real Chrome.
func TestSuspensionInBrowser(t *testing.T) {
	if testing.Short() {
		t.Skip("essai de navigateur sauté en mode court")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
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
	data := t.TempDir()
	st, err := store.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, _ := st.CreateProject("newton", "u", "main")
	st.SetLaunch(p.ID, "done", "", "")
	tk, err := st.CreateTicket(p.ID, "feature", "Mise à jour : ne plus attendre", "d")
	if err != nil {
		t.Fatal(err)
	}

	pilot := &held{}
	app := httptest.NewServer(web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}),
		DataDir: data, Version: "013ccbdaaaaaaa", Updates: pilot}))
	defer app.Close()
	// /etat?attente=… : suspended, waiting for that; without "attente", no suspension.
	drive := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		s := update.Status{Auto: true, Newer: "d89c8ebaaaaaaa", Phase: update.PhaseWaiting, Target: "d89c8ebaaaaaaa",
			Waiting: r.URL.Query().Get("attente")}
		s.Suspended = s.Waiting != ""
		pilot.set(s)
	}))
	defer drive.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/suspension.mjs", app.URL, drive.URL, chrome,
		"/projets/"+strconv.FormatInt(p.ID, 10), "/tickets/"+strconv.FormatInt(tk.ID, 10)+"?partie=design").CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("navigateur inutilisable ici")
	}
	if err != nil {
		t.Fatal(err)
	}
}
