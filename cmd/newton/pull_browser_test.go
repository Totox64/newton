package main

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// The cards of the integration column hold a second link, tried with the mouse in a real Chrome. Skipped where Node or
// Chrome are missing. NEWTON_CAPTURES=<directory> also keeps screenshots.
func TestPullRequestCardInBrowser(t *testing.T) {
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
	st, err := storetest.Open(data + "/newton.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, err := st.CreateProject("boutique", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	st.SetLaunch(p.ID, "done", "", "")
	for i, c := range []struct{ title, ready, refusal string }{
		{"Alpha", "", ""}, {"Bravo", "verte", ""}, {"Charlie", "verte", "Auto merge is not allowed for this repository"},
	} {
		tk, err := st.CreateTicket(p.ID, "feature", c.title, "d")
		if err != nil {
			t.Fatal(err)
		}
		st.UpdateTicket(tk.ID, func(x *store.Ticket) {
			x.Step, x.State = "integration", "ci"
			x.PRNumber, x.PRURL = 210+i, "https://github.invalid/a/b/pull/1"
			x.PRReady, x.AutoMergeRefusal = c.ready, c.refusal
		})
	}
	srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data, Version: "aaa"}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/pull.mjs", srv.URL, chrome, os.Getenv("NEWTON_CAPTURES")).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("la carte avec un lien de PR ne se comporte pas comme attendu :", err)
	}
}
