package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// The block of the defects reported outside a ticket, the creation window it fills and its layout are tried in a real
// Chrome. Skipped where Node or Chrome are missing. NEWTON_CAPTURES=<directory> also keeps screenshots.
func TestFindingsInBrowser(t *testing.T) {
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
	origin, err := st.CreateTicket(p.ID, "feature", "Mettre Newton à jour depuis les réglages", "Demande d'origine.")
	must(err)
	_, err = st.UpdateTicket(origin.ID, func(x *store.Ticket) { x.Step, x.State = "recette", "validation" })
	must(err)
	must(st.PutSection(origin.ID, "spec", "Contenu de la partie."))
	must(st.PutPart(origin.ID, "developpement", "Contenu de la partie.", false, []store.Finding{
		{Title: "TestButtonInstallsTheTarget échoue selon les fichiers laissés dans /tmp",
			Description: "Dans `internal/update`, le sous-test `coupé#01` tronque l'adresse de la base.\n\nPour reproduire : \"make check\" <deux fois>."},
		{Title: "TestButtonInstallsTheTarget laisse des bases dans /tmp", Description: "Les fichiers `/tmp/TestButtonInstallsTheTargetcoupé` restent."},
		{Title: "Un défaut qui a son ticket", Description: "Constaté dans la file des commandes, quand la machine est chargée."},
		{Title: "Test instable : la file des commandes dépasse son délai", Description: "Reproduction non connue."},
	}))
	found, err := st.Findings(origin.ID)
	must(err)
	_, err = st.CreateTicketFromFinding(p.ID, found[2].ID, 0, false, "bug",
		"Un titre de ticket très long, sur plusieurs lignes, avec TestButtonInstallsTheTargetAndEveryOtherTargetOfTheMachine", "d", nil)
	must(err)
	gone, err := st.CreateTicketFromFinding(p.ID, found[3].ID, 0, false, "bug", "Test instable de la file des commandes", "d", nil)
	must(err)
	_, err = st.UpdateTicket(gone.ID, func(x *store.Ticket) { x.Archived = true })
	must(err)

	// A second ticket for « Traiter ici » and « Pas le même sujet », with an existing ticket an agent works on.
	other, err := st.CreateTicket(p.ID, "bug", "Menu de la fiche coupé sur petit écran, avec TestButtonInstallsTheTargetAndEveryOtherTarget", "d")
	must(err)
	_, err = st.UpdateTicket(other.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "developpement", "running", "developpeur" })
	must(err)
	here, err := st.CreateTicket(p.ID, "feature", "Exporter les mesures d'un projet", "Demande d'origine.")
	must(err)
	_, err = st.UpdateTicket(here.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "developpement", "running", "developpeur" })
	must(err)
	must(st.PutSection(here.ID, "spec", "Contenu de la partie."))
	must(st.PutPart(here.ID, "developpement", "Contenu de la partie.", false, []store.Finding{
		{Title: "L'export CSV perd les accents", Description: "Le fichier exporté s'ouvre avec des caractères illisibles."},
		{Title: "Le menu « ⋯ » sort de l'écran sur mobile", Description: "Constaté sur la fiche.", Existing: other.ID},
		{Title: "La date d'un ticket terminé est en UTC", Description: "Constaté dans la liste."},
	}))
	treated, err := st.Findings(here.ID)
	must(err)

	// A third ticket waiting for the validation of its recette, where « Traiter ici » is to be confirmed.
	late, err := st.CreateTicket(p.ID, "feature", "Imprimer le récapitulatif", "Demande d'origine.")
	must(err)
	_, err = st.UpdateTicket(late.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = "recette", "validation", "testeur" })
	must(err)
	must(st.PutSection(late.ID, "spec", "Contenu de la partie."))
	must(st.PutPart(late.ID, "developpement", "Contenu de la partie.", false, []store.Finding{
		{Title: "Le total s'arrondit à l'euro sur la page d'impression", Description: "Constaté à l'impression."},
		{Title: "Le bouton « Vider le panier » reste actif", Description: "Constaté sur le panier vide."},
	}))
	sent, err := st.Findings(late.ID)
	must(err)

	srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data, Version: "aaa"}))
	defer srv.Close()
	// What happens elsewhere while the browser looks, and the number of tickets.
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var err error
		switch q.Get("do") {
		case "rewrite": // the displayed part changes
			err = st.ReplaceSection(origin.ID, "developpement", q.Get("text"))
		case "spec": // the displayed part of the third ticket changes
			err = st.ReplaceSection(late.ID, "spec", q.Get("text"))
		case "place": // the third ticket moves
			_, err = st.UpdateTicket(late.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = q.Get("step"), q.Get("state"), "testeur" })
		case "late": // where the third ticket and its defects stand
			var now store.Ticket
			var found []store.Finding
			if now, err = st.Ticket(late.ID); err == nil {
				if found, err = st.Findings(late.ID); err == nil {
					err = json.NewEncoder(w).Encode(fmt.Sprintf("%s %s %t %t", now.Step, now.State, found[0].Here, found[1].Here))
				}
			}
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
	out, err := browserCommand(t, ctx, node, "testdata/findings.mjs", srv.URL, chrome, os.Getenv("NEWTON_CAPTURES"), drive.URL,
		fmt.Sprint(here.ID), fmt.Sprint(treated[0].ID), fmt.Sprint(treated[1].ID),
		fmt.Sprint(late.ID), fmt.Sprint(sent[0].ID), fmt.Sprint(sent[1].ID)).CombinedOutput()
	t.Logf("\n%s", strings.TrimSpace(string(out)))
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("les défauts signalés ne se comportent pas comme attendu :", err)
	}
}
