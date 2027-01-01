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

// The block of several questions holds in a wide and in a narrow window, and a typed answer survives the live update:
// tried in a real Chrome.
func TestSeveralQuestionsInBrowser(t *testing.T) {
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
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := st.CreateProject("newton", "u", "main")
	must(err)
	must(st.SetLaunch(p.ID, "done", "", ""))
	sub, err := st.CreateSubscription("essai", "jeton")
	must(err)
	tk, err := st.CreateTicket(p.ID, "feature", "Exporter les clients", "Demande.")
	must(err)
	r, err := st.StartRun(tk.ID, sub.ID, "analyste", "opus")
	must(err)
	_, err = st.AskQuestions(tk.ID, r.ID, []string{
		"Quelles **colonnes** exporter ? Le modèle est dans `internal/exports/clients/colonnes_disponibles_par_defaut_pour_l_export.go`.",
		"Quel séparateur : virgule ou point-virgule ?",
		"Qui peut exporter : tous les comptes, ou les administrateurs seulement ?",
	})
	must(err)
	must(st.FinishRun(r.ID, "question", store.RunOutcome{}))
	_, err = st.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.Step, x.State, x.Agent = "specification", "question", "analyste"
	})
	must(err)

	srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data}))
	t.Cleanup(srv.Close)
	// A change made elsewhere, which the open page has to pick up.
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := st.CreateTicket(p.ID, "bug", r.URL.Query().Get("titre"), "d"); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	t.Cleanup(drive.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := browserCommand(t, ctx, node, "testdata/questions.mjs", chrome, srv.URL, drive.URL,
		strconv.FormatInt(tk.ID, 10)).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("le bloc à plusieurs questions ne se comporte pas comme attendu :", err)
	}
}
