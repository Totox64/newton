package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// The creation of several tickets in one go from the block of the defects is tried in a real Chrome. Skipped where Node
// or Chrome are missing. NEWTON_CAPTURES=<directory> also keeps screenshots.
func TestBatchInBrowser(t *testing.T) {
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
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := st.CreateProject("newton", "u", "main")
	must(err)
	must(st.SetLaunch(p.ID, "done", "", ""))
	origin, err := st.CreateTicket(p.ID, "feature", "Journal : filtrer les exécutions par agent", "Demande d'origine.")
	must(err)
	_, err = st.UpdateTicket(origin.ID, func(x *store.Ticket) { x.Step, x.State = "recette", "validation" })
	must(err)
	must(st.PutSection(origin.ID, "spec", "Contenu de la partie."))
	must(st.PutPart(origin.ID, "developpement", "Contenu de la partie.", false, []store.Finding{
		{Title: "Journal : la durée d'une exécution coupée reste vide", Description: "Les totaux l'ignorent sans le dire."},
		{Title: "Réglages : le message d'erreur d'un token refusé sort de son cadre sur téléphone", Description: "Avec `TestButtonInstallsTheTargetAndEveryOtherTargetOfTheMachine`."},
		{Title: "Mesures : le tri par coût repart à zéro", Description: "Passer de 7 à 30 jours."},
		{Title: "README : l'option --port n'est pas décrite", Description: "`newton serve --help` la liste."},
		{Title: "Deux espaces avant le coût", Description: "Visible en copiant la ligne."},
	}))
	found, err := st.Findings(origin.ID)
	must(err)
	must(st.SetFindingDismissed(origin.ID, found[4].ID, true))

	srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data, Version: "aaa"}))
	defer srv.Close()
	// What happens elsewhere while the browser looks, and the number of tickets.
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var err error
		switch q.Get("do") {
		case "rewrite": // the displayed part changes
			err = st.ReplaceSection(origin.ID, "developpement", q.Get("text"))
		case "dismiss": // the second defect is set aside from another tab
			err = st.SetFindingDismissed(origin.ID, found[1].ID, true)
		case "more": // another pass reports two defects
			err = st.PutPart(origin.ID, "revue", "Contenu de la partie.", false, []store.Finding{
				{Title: "Un premier défaut de plus", Description: "d"}, {Title: "Un second défaut de plus", Description: "d"}})
		case "tickets":
			var all []store.Ticket
			if all, err = st.TicketsByProject(p.ID); err == nil {
				err = json.NewEncoder(w).Encode(len(all))
			}
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	defer drive.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := browserCommand(t, ctx, node, "testdata/lot.mjs", srv.URL, chrome, os.Getenv("NEWTON_CAPTURES"), drive.URL).CombinedOutput()
	t.Logf("\n%s", strings.TrimSpace(string(out)))
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("la création par lot ne se comporte pas comme attendu :", err)
	}
}
