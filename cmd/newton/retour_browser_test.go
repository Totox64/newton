package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// The way back to the board after a decision, or a ticket creation, is taken in a real Chrome. Skipped where Node or Chrome are missing.
// NEWTON_CAPTURES=<directory> also keeps screenshots.
func TestReturnToBoardInBrowser(t *testing.T) {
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
	_, err = st.CreateSubscription("essai", "jeton")
	must(err)
	spec := func(title string) int64 {
		t.Helper()
		tk, err := st.CreateTicket(p.ID, "feature", title, "Demande.")
		must(err)
		_, err = st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State = "specification", "validation" })
		must(err)
		for _, part := range []string{"spec", "design", "architecture"} {
			must(st.PutSection(tk.ID, part, "Contenu de la partie."))
		}
		return tk.ID
	}
	ids := map[string]int64{
		"journey": spec("Fiche ouverte depuis le Kanban : revenir au Kanban après une décision ou un réglage"),
		"refused": spec("Décision refusée puis renvoyée"),
		"gone":    spec("Formulaire disparu"),
	}
	other, err := st.CreateTicket(p.ID, "feature", "Carte déplacée ailleurs", "d")
	must(err)
	ids["other"] = other.ID

	sink := &dragSink{}
	srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data, Version: "aaa", Usage: sink}))
	defer srv.Close()
	// What happens elsewhere while the browser looks, and the usage rows recorded so far.
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var err error
		switch q.Get("do") {
		case "move":
			_, err = st.UpdateTicket(other.ID, func(x *store.Ticket) { x.Step = "revue" })
		case "start": // the ticket no longer waits for its decision
			_, err = st.UpdateTicket(ids["gone"], func(x *store.Ticket) { x.Step, x.State = "developpement", "running" })
		case "specify": // a new ticket leaves the backlog
			var id int64
			if id, err = strconv.ParseInt(q.Get("id"), 10, 64); err == nil {
				_, err = st.UpdateTicket(id, func(x *store.Ticket) { x.Step = "specification" })
			}
		case "usage":
			sink.mu.Lock()
			defer sink.mu.Unlock()
			err = json.NewEncoder(w).Encode(sink.rows)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	defer drive.Close()

	list, err := json.Marshal(ids)
	must(err)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/retour.mjs", srv.URL, chrome, string(list), os.Getenv("NEWTON_CAPTURES"), drive.URL).CombinedOutput()
	t.Logf("\n%s", strings.TrimSpace(string(out)))
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("le retour au Kanban ne se comporte pas comme attendu :", err)
	}
}
