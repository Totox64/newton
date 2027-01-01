package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/update"
	"newton/internal/web"
	"newton/internal/workflow"
)

// decisionPage is a ticket waiting for one kind of decision.
type decisionPage struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
}

// The link to the action block is measured and used in a real Chrome. Skipped where Node or Chrome are missing.
// NEWTON_CAPTURES=<directory> also keeps screenshots.
func TestDecisionInBrowser(t *testing.T) {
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
	sub, err := st.CreateSubscription("essai", "jeton")
	must(err)

	// Much longer than two screens of 900 px.
	long := strings.Repeat("Un paragraphe de la spec, assez long pour occuper de la place à l'écran avant le bloc d'action.\n\n", 60) + "Dernière ligne."
	ticket := func(title, step, state string, sections ...string) store.Ticket {
		t.Helper()
		tk, err := st.CreateTicket(p.ID, "feature", title, "Demande.")
		must(err)
		tk, err = st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State = step, state })
		must(err)
		for _, part := range sections {
			must(st.PutSection(tk.ID, part, long))
		}
		return tk
	}

	question := ticket("Question", "developpement", "question", "developpement")
	run, err := st.StartRun(question.ID, sub.ID, "developpeur", "sonnet")
	must(err)
	must(st.FinishRun(run.ID, "done", store.RunOutcome{}))
	_, err = st.AskQuestion(question.ID, run.ID, "Laquelle ?")
	must(err)
	proposal, err := st.CreateProposal(p.ID, "feature", "Proposition", long, store.Origin{Audit: "1", Pass: "usage"})
	must(err)
	stopped := ticket("Arrêté", "revue", "failed", "revue")
	noCommit := ticket("Sans commit", "integration", "failed", "recette")
	for id, message := range map[int64]string{stopped.ID: "Échec.", noCommit.ID: workflow.NoCommitPrefix} {
		_, err = st.UpdateTicket(id, func(x *store.Ticket) { x.Error = message })
		must(err)
	}
	// The two stops of a ticket with a design.
	designed := func(title, agent string, sections ...string) int64 {
		t.Helper()
		tk := ticket(title, "specification", "validation", sections...)
		_, err := st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.TouchesUI, x.Agent = true, agent })
		must(err)
		return tk.ID
	}
	pages := []decisionPage{
		{"maquette", designed("Maquette", "designer", "spec", "design")},
		{"architecture", designed("Architecture", "", "spec", "design", "architecture")},
		{"spec", ticket("Spec", "specification", "validation", "spec", "architecture").ID},
		{"question", question.ID},
		{"recette", ticket("Recette", "recette", "validation", "spec", "recette").ID},
		{"proposition", proposal.ID},
		{"cifiles", ticket("CI", "integration", "cifiles", "recette").ID},
		{"arrete", stopped.ID},
		{"nocommit", noCommit.ID},
	}

	// A ticket whose sheet is open while it starts and stops waiting.
	live := ticket("En direct", "specification", "running", "spec")

	sink := &dragSink{}
	// Suspended launches add a banner to the sticky top bar.
	pilot := &held{}
	srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data, Version: "aaa", Usage: sink, Updates: pilot}))
	defer srv.Close()
	// Changes made elsewhere, that the live update must show.
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var err error
		switch q.Get("do") {
		case "suspend": // the longest banner: what is still waited for is spelled out
			pilot.set(update.Status{Auto: true, Newer: "d89c8ebaaaaaaa", Phase: update.PhaseWaiting, Target: "d89c8ebaaaaaaa",
				Suspended: true, Waiting: "2 exécutions d'agent et 1 intégration en cours"})
		case "resume":
			pilot.set(update.Status{Auto: true})
		case "wait", "done":
			_, err = st.UpdateTicket(live.ID, func(x *store.Ticket) {
				x.State = map[string]string{"wait": "validation", "done": "running"}[q.Get("do")]
			})
		case "write": // a text that the page shows once updated
			err = st.PutSection(live.ID, "spec", q.Get("text")+"\n\n"+long)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	defer drive.Close()

	list, err := json.Marshal(pages)
	must(err)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := browserCommand(t, ctx, node, "testdata/decision.mjs", srv.URL, chrome, string(list), os.Getenv("NEWTON_CAPTURES"),
		drive.URL, strconv.FormatInt(live.ID, 10)).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("l'accès à l'action ne se comporte pas comme attendu :", err)
	}
	// A validation made after following the link is counted as the same action as today.
	sink.mu.Lock()
	defer sink.mu.Unlock()
	var validations []string
	for _, u := range sink.rows {
		if u.Action == store.ActValider {
			validations = append(validations, u.Result+" "+u.Screen)
		}
	}
	want := []string{store.UsageAcceptee + " " + store.ScreenFiche, store.UsageAcceptee + " " + store.ScreenATraiter}
	if !slices.Equal(validations, want) {
		t.Errorf("usage : %v, attendu %v", validations, want)
	}
}
