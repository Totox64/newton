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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// usageRows keeps what the browser made the server record.
type usageRows struct {
	mu   sync.Mutex
	rows []store.Usage
}

func (u *usageRows) Record(row store.Usage) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rows = append(u.rows, row)
}

// The defects of the inbox, decided before a validation, are tried in a real Chrome. Skipped where Node or Chrome are
// missing. NEWTON_CAPTURES=<directory> also keeps screenshots.
func TestInboxFindingsInBrowser(t *testing.T) {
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
	at := func(id int64, step, state string) error {
		_, err := st.UpdateTicket(id, func(x *store.Ticket) { x.Step, x.State, x.Agent = step, state, "" })
		return err
	}
	recette, err := st.CreateTicket(p.ID, "feature", "Mettre Newton à jour depuis les réglages", "Demande d'origine.")
	must(err)
	must(at(recette.ID, "recette", "validation"))
	must(st.PutSection(recette.ID, "recette", strings.Repeat("Un critère vérifié dans la copie.\n\n", 30)))
	must(st.PutPart(recette.ID, "developpement", "Contenu.", false, []store.Finding{
		{Title: "TestButtonInstallsTheTargetAndEveryOtherTarget échoue selon les fichiers laissés dans /tmp",
			Description: "Dans `internal/update`, le sous-test `coupé#01` tronque l'adresse de la base."},
		{Title: "L'export CSV perd les accents", Description: "Le fichier exporté est illisible.\n\nPour reproduire : \"make check\" <deux fois>."},
		{Title: "La date d'un ticket terminé est en UTC", Description: "Constaté dans la liste."},
	}))
	found, err := st.Findings(recette.ID)
	must(err)
	spec, err := st.CreateTicket(p.ID, "feature", "Le ticket suivant", "d")
	must(err)
	must(at(spec.ID, "specification", "validation"))
	must(st.PutSection(spec.ID, "spec", "La spec."))

	usage := &usageRows{}
	srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data,
		Usage: usage, Version: "aaa"}))
	defer srv.Close()
	// What happens elsewhere while the browser looks, and the number of tickets.
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		switch r.URL.Query().Get("do") {
		case "leave": // the ticket leaves the inbox
			err = at(recette.ID, "integration", "ci")
		case "back":
			err = at(recette.ID, "recette", "validation")
		case "pause", "resume":
			_, err = st.UpdateTicket(recette.ID, func(x *store.Ticket) { x.Paused = r.URL.Query().Get("do") == "pause" })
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
	args := []string{"testdata/inbox_findings.mjs", srv.URL, chrome, os.Getenv("NEWTON_CAPTURES"), drive.URL,
		fmt.Sprint(recette.ID), fmt.Sprint(spec.ID)}
	for _, f := range found {
		args = append(args, fmt.Sprint(f.ID))
	}
	out, err := browserCommand(t, ctx, node, args...).CombinedOutput()
	t.Logf("\n%s", strings.TrimSpace(string(out)))
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("les défauts d'« À traiter » ne se comportent pas comme attendu :", err)
	}

	// What the browser really sent: every decision is counted on the inbox.
	usage.mu.Lock()
	defer usage.mu.Unlock()
	var actions []string
	for _, row := range usage.rows {
		if row.Action == store.ActOuvrirEcran {
			continue
		}
		if row.Screen != store.ScreenATraiter || row.TicketID != recette.ID || row.Journey == "" {
			t.Errorf("décision mal comptée : %+v", row)
		}
		actions = append(actions, row.Action+" "+row.Result)
	}
	want := []string{
		store.ActEcarterDefaut + " " + store.UsageAcceptee,
		store.ActCreerTicket + " " + store.UsageRefusee,
		store.ActCreerTicket + " " + store.UsageRefusee,
		store.ActCreerTicket + " " + store.UsageAcceptee,
		store.ActTraiterDefautIci + " " + store.UsageRefusee,
		store.ActTraiterDefautIci + " " + store.UsageAcceptee,
	}
	if !slices.Equal(actions, want) {
		t.Errorf("actions : %q, attendu %q", actions, want)
	}
}
