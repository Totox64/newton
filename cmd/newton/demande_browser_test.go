package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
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

// « Modifier la demande » in a real Chrome: opening, removing and restoring a piece with the keyboard, adding files,
// closing, a refusal, and a ticket that leaves during the input. NEWTON_CAPTURES=<dir> also keeps screenshots.
func TestEditRequestInBrowser(t *testing.T) {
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
	parent, err := st.CreateTicket(p.ID, "feature", "Page Mesures : export CSV", "Parent.")
	if err != nil {
		t.Fatal(err)
	}
	tk, err := st.CreateTicket(p.ID, "feature", "Essai", "Demande.")
	if err != nil {
		t.Fatal(err)
	}
	app := web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data})
	dir := filepath.Join(data, "pieces", strconv.FormatInt(tk.ID, 10), "utilisateur")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ancien-journal.txt", "ecran-mesures.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	// The script asks the test server to start the ticket, as the scheduler would.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/test/depart" {
			ok, err := st.Claim(tk.ID, "idle")
			if err == nil && ok {
				_, err = st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.Agent = "specification", "analyste" })
			}
			if err != nil || !ok {
				http.Error(w, "départ impossible", http.StatusInternalServerError)
			}
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/demande.mjs", chrome, srv.URL, strconv.FormatInt(tk.ID, 10),
		strconv.FormatInt(parent.ID, 10), t.TempDir(), os.Getenv("NEWTON_CAPTURES")).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("« Modifier la demande » ne se comporte pas comme attendu :", err)
	}
}
