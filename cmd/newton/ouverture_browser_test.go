package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// What the sheet shows does not move with the live update: neither the part opened by default, nor a chosen tab,
// nor the original request folded or unfolded by the user. Tried in a real Chrome.
func TestSheetOpeningInBrowser(t *testing.T) {
	t.Parallel()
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
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p, err := st.CreateProject("boutique", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	// Three tickets: one being developed, one in the Backlog, one with nothing written yet.
	var ids []int64
	for _, c := range []struct {
		step, state, agent string
		parts              []string
	}{
		{"developpement", "running", "developpeur", []string{"spec", "design", "architecture"}},
		{"backlog", "idle", "", nil},
		{"specification", "question", "analyste", nil},
	} {
		tk, err := st.CreateTicket(p.ID, "feature", "Ouverture", "Demande.")
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range c.parts {
			if err := st.PutSection(tk.ID, part, "texte "+part); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = c.step, c.state, c.agent }); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, tk.ID)
	}

	app := web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data})
	// The script asks the test server for the changes an agent or the engine would make.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.URL.Query().Get("ticket"), 10, 64)
		var err error
		switch r.URL.Path {
		case "/test/ecrire":
			err = st.PutSection(id, "developpement", "texte développement")
		case "/test/revue":
			_, err = st.UpdateTicket(id, func(x *store.Ticket) { x.Step, x.State, x.Agent = "revue", "idle", "relecteur" })
		case "/test/pause": // toggles the pause: a change the page shows
			_, err = st.UpdateTicket(id, func(x *store.Ticket) { x.Paused = !x.Paused })
		default:
			app.ServeHTTP(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	args := []string{"testdata/ouverture.mjs", chrome, srv.URL}
	for _, id := range ids {
		args = append(args, strconv.FormatInt(id, 10))
	}
	out, err := exec.CommandContext(ctx, node, args...).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("l'ouverture de la fiche ne se comporte pas comme attendu :", err)
	}
}
