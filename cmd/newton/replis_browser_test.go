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

// The runs of the Éclaireur and of the Auditeur are folded under the board; what the user unfolds stays unfolded when
// a new audit updates the page: tried in a real Chrome.
func TestRunsFoldedInBrowser(t *testing.T) {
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
	p, err := st.CreateProject("newton", "git@github.com:moi/newton.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetNewton(p.ID, true); err != nil {
		t.Fatal(err)
	}
	sub, err := st.CreateSubscription("perso", "tok")
	if err != nil {
		t.Fatal(err)
	}
	outcome := store.RunOutcome{DurationMS: 65000, InputTokens: 700000, OutputTokens: 11000, CostUSD: 1.25}
	var live int64 // the run that is still running, 0 if none
	// run records a run of an agent without a ticket, linked to a pass if audit is not 0, finished unless running.
	run := func(agent string, audit int64, pass string, running bool) error {
		r, err := st.StartProjectRun(p.ID, sub.ID, agent, "opus")
		if err != nil {
			return err
		}
		if audit != 0 {
			if err := st.AddAuditRun(audit, r.ID, pass); err != nil {
				return err
			}
		}
		if running {
			live = r.ID
			return nil
		}
		return st.FinishRun(r.ID, "done", outcome)
	}
	var open int64 // the audit that is not closed yet
	audit := func(running bool) error {
		a, ok, err := st.CreateAudit(p.ID, false, time.Now())
		if err != nil || !ok {
			return errors.Join(err, errors.New("audit non créé"))
		}
		open = a.ID
		if err := run("auditeur", a.ID, store.PassFiabilite, false); err != nil {
			return err
		}
		return run("auditeur", a.ID, store.PassUsage, running)
	}
	abandon := func() error {
		if live != 0 {
			if err := st.FinishRun(live, "done", outcome); err != nil {
				return err
			}
			live = 0
		}
		if _, err := st.ClaimAudit(open); err != nil {
			return err
		}
		if err := st.FailPass(open, "arrêt", false, time.Now()); err != nil {
			return err
		}
		_, err := st.AbandonAudit(open, time.Now())
		return err
	}
	for _, step := range []func() error{
		func() error { return run("eclaireur", 0, "", false) },
		func() error { return audit(false) }, abandon,
		func() error { return audit(false) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}

	app := web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data})
	// The script asks the test server for a new audit, as the engine would start it.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/test/audit" {
			err := abandon()
			if err == nil {
				err = audit(true)
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/replis.mjs", chrome, srv.URL, strconv.FormatInt(p.ID, 10)).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("les replis ne se comportent pas comme attendu :", err)
	}
}
