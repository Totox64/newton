package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store/storetest"
	"newton/internal/update"
	"newton/internal/web"
)

// anchorState is one state of the top bar in which the links to a section are tried.
type anchorState struct {
	Name    string `json:"name"`
	Base    string `json:"base"`
	Drive   string `json:"drive"`
	Project int64  `json:"project"`
	Ticket  int64  `json:"ticket"` // a ticket waiting for a decision
	Bar     string `json:"bar"`    // selector proving that the bar is in the wanted state
}

// A link to a section shows its title below the sticky top bar, whatever the height of the bar: tried in a real Chrome.
// NEWTON_CAPTURES=<directory> also keeps screenshots.
func TestSectionLinksInBrowser(t *testing.T) {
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

	// serve starts Newton with that machine state and that project, and returns the state of its bar.
	serve := func(project string, sched engine.SchedState) anchorState {
		t.Helper()
		data := t.TempDir()
		st, err := storetest.Open(filepath.Join(data, "newton.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		stub := &machineStub{&schedStub{Engine: engine.New(engine.Deps{Store: st, DataDir: data})}}
		stub.set(sched)
		pilot := &held{}
		pilot.set(update.Status{Auto: true})
		srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: stub, DataDir: data, Updates: pilot}))
		t.Cleanup(srv.Close)
		// The first page seeded is the one of the ticket waiting for the validation of its spec.
		pages := seedNarrow(t, st, "", "ancre", project)
		_, id, _ := strings.Cut(pages[0].URL, "?ticket=")
		ticket, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		// A long part, so that the action block is far below the top of the page.
		if err := st.PutSection(ticket, "spec", strings.Repeat("Un paragraphe de la spec.\n\n", 60)); err != nil {
			t.Fatal(err)
		}
		projects, err := st.Projects()
		if err != nil {
			t.Fatal(err)
		}
		drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s := update.Status{Auto: true}
			if r.URL.Query().Has("suspendu") {
				s.Suspended, s.Waiting, s.Phase = true, "2 exécutions d'agent et 1 intégration en cours", update.PhaseWaiting
			}
			pilot.set(s)
		}))
		t.Cleanup(drive.Close)
		return anchorState{Base: srv.URL, Drive: drive.URL, Project: projects[0].ID, Ticket: ticket, Bar: "header.bar"}
	}

	normal := serve("newton", machineState(8, 8, 0, 0))
	normal.Name = "barre normale"

	list, err := json.Marshal([]anchorState{normal})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/ancre.mjs", chrome, string(list), os.Getenv("NEWTON_CAPTURES")).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("un lien vers une section ne montre pas son titre :", err)
	}
}
