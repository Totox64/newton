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
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// A pass unfolded by the user stays unfolded when a new pass updates the page: tried in a real Chrome.
func TestPassesInBrowser(t *testing.T) {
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
	tk, err := st.CreateTicket(p.ID, "feature", "Passes", "Demande.")
	if err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"texte un", "texte deux"} {
		if err := st.PutSection(tk.ID, "developpement", content); err != nil {
			t.Fatal(err)
		}
	}

	app := web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data})
	// The script asks the test server for a new pass, as an agent would write it.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/test/passe" {
			if err := st.PutSection(tk.ID, "developpement", "texte trois"); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/passes.mjs", chrome, srv.URL, strconv.FormatInt(tk.ID, 10)).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("les passes ne se comportent pas comme attendu :", err)
	}
}
