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
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/update"
	"newton/internal/web"
)

// machineStub is the engine of the machine summary trial: a chosen state on a machine of known size.
type machineStub struct{ *schedStub }

func (s machineStub) QuotaStatus() engine.QuotaState {
	return cappedEngine{s.Engine}.QuotaStatus()
}

// machineState builds a state with that many running and waiting commands.
func machineState(used, running, queued int, stalled time.Duration) engine.SchedState {
	st := engine.SchedState{Capacity: 10, Used: used, Free: max(10-used, 0), Over: used > 10, Agents: 3, MaxAgents: 5, Stalled: stalled}
	since := time.Now().Add(-283 * time.Second)
	for i := range running {
		st.Running = append(st.Running, engine.SchedCmd{TicketID: int64(i + 1), ProjectID: 1, Command: "go test ./...", Weight: 1, Since: since})
	}
	for i := range queued {
		st.Queue = append(st.Queue, engine.SchedCmd{TicketID: int64(i + 20), ProjectID: 1, Command: "make check", Weight: 3, Since: since})
	}
	return st
}

// The machine summary of the top bar in a real Chrome: live update, keyboard, anchor of the « Machine » block and
// narrow windows. NEWTON_CAPTURES=<directory> also keeps screenshots.
func TestMachineSummaryInBrowser(t *testing.T) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	run := func(t *testing.T, args ...string) {
		t.Helper()
		out, err := exec.CommandContext(ctx, node, args...).CombinedOutput()
		t.Logf("\n%s", out)
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 77 {
			t.Skip("essai de navigateur impossible ici")
		}
		if err != nil {
			t.Fatal("le résumé de la machine n'est pas celui attendu :", err)
		}
	}
	open := func(t *testing.T) (*store.Store, string, *machineStub) {
		t.Helper()
		data := t.TempDir()
		st, err := storetest.Open(filepath.Join(data, "newton.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st, data, &machineStub{&schedStub{Engine: engine.New(engine.Deps{Store: st, DataDir: data})}}
	}

	// The longest bar: both alerts, a queue, an 80-character project name, a new version, an exhausted
	// subscription and suspended launches.
	t.Run("narrow", func(t *testing.T) {
		st, data, stub := open(t)
		stub.set(machineState(14, 3, 12, 12*time.Minute))
		pilot := &held{}
		pilot.set(update.Status{Auto: true, Suspended: true, Waiting: "deux commandes en cours", Phase: update.PhaseWaiting})
		srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: stub, DataDir: data, Updates: pilot,
			Update: func() string { return "d89c8ebaaaaaaa" }}))
		t.Cleanup(srv.Close)
		pages := seedNarrow(t, st, srv.URL, "pire état", strings.Repeat("m", 80))
		subs, err := st.Subscriptions()
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetExhaustedUntil(subs[0].ID, time.Now().Add(2*time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
		projects, err := st.Projects()
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages,
			narrowPage{Name: "pire état · Kanban", URL: srv.URL + "/projets/" + strconv.FormatInt(projects[0].ID, 10), Expected: "main .board"},
			narrowPage{Name: "pire état · Projets", URL: srv.URL + "/projets", Expected: "main #machine"},
			narrowPage{Name: "pire état · Réglages", URL: srv.URL + "/reglages", Expected: "main h1"})
		// Proves that the measured bar is the longest one.
		for i := range pages {
			pages[i].Expected = "body:has(.bar .susp):has(.bar .update):has(.bar .sub.quota):has(#machine-resume.over.stalled) " + pages[i].Expected
		}
		list, err := json.Marshal(pages)
		if err != nil {
			t.Fatal(err)
		}
		run(t, "testdata/etroit.mjs", chrome, string(list))
	})

	t.Run("behaviour", func(t *testing.T) {
		st, data, stub := open(t)
		var first int64
		// Enough projects for « Projets » to scroll, so that the anchor really has to clear the bar.
		for i := range 30 {
			p, err := st.CreateProject("newton"+strconv.Itoa(i), "u", "main")
			if err != nil {
				t.Fatal(err)
			}
			st.SetLaunch(p.ID, "done", "", "")
			if i == 0 {
				first = p.ID
			}
		}
		// The highest bar these anchors have to clear: three subscriptions and an alert.
		for _, name := range []string{"perso", "pro", "équipe"} {
			if _, err := st.CreateSubscription(name, "jeton-"+name); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.SetExhaustedUntil(1, time.Now().Add(2*time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
		cases := map[string]engine.SchedState{
			"repos":   machineState(8, 8, 0, 0),
			"attente": machineState(8, 8, 2, 0),
			"alertes": machineState(14, 8, 12, 12*time.Minute),
		}
		stub.set(cases["repos"])
		pilot := &held{}
		srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: stub, DataDir: data, Version: "aaa", Updates: pilot}))
		t.Cleanup(srv.Close)
		drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			c, ok := cases[q.Get("cas")]
			if !ok {
				http.Error(w, "cas inconnu", http.StatusNotFound)
				return
			}
			s := update.Status{Auto: true}
			if q.Has("suspendu") {
				s.Suspended, s.Waiting, s.Phase = true, "deux commandes en cours", update.PhaseWaiting
			}
			pilot.set(s)
			stub.set(c)
		}))
		t.Cleanup(drive.Close)
		run(t, "testdata/machine.mjs", srv.URL, drive.URL, chrome, "/projets/"+strconv.FormatInt(first, 10), os.Getenv("NEWTON_CAPTURES"))
	})
}
