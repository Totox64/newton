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

// The consumption of the subscriptions in the top bar, in a real Chrome: narrow and wide windows, mouse, keyboard and
// live update. NEWTON_CAPTURES=<directory> also keeps screenshots.
func TestUsageBarInBrowser(t *testing.T) {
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
	t.Cleanup(cancel)
	run := func(t *testing.T, args ...string) {
		t.Helper()
		args = append([]string{"testdata/consommation.mjs", chrome, os.Getenv("NEWTON_CAPTURES")}, args...)
		out, err := exec.CommandContext(ctx, node, args...).CombinedOutput()
		t.Logf("\n%s", out)
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 77 {
			t.Skip("essai de navigateur impossible ici")
		}
		if err != nil {
			t.Fatal("la consommation dans la barre n'est pas celle attendue :", err)
		}
	}

	t.Run("layout", func(t *testing.T) {
		t.Parallel()
		var pages []narrowPage
		for _, c := range []struct{ label, first string }{
			{"trois abonnements", "perso"},
			{"nom de 80 caractères", strings.Repeat("m", 80)},
		} {
			st, data := usageStore(t)
			tk := usageSeed(t, st, c.first)
			srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: cappedEngine{engine.New(engine.Deps{Store: st, DataDir: data})}, DataDir: data}))
			t.Cleanup(srv.Close)
			paths := []string{"/a-traiter", "/tickets/" + strconv.FormatInt(tk.ID, 10), "/reglages"}
			if c.first == "perso" {
				// Not with the long name: the weights panel of the Kanban overflows by itself, whatever the bar does.
				paths = append(paths, "/projets/1")
			}
			for _, path := range paths {
				pages = append(pages, narrowPage{Name: c.label + " · " + path, URL: srv.URL + path})
			}
		}
		list, err := json.Marshal(pages)
		if err != nil {
			t.Fatal(err)
		}
		run(t, "layout", string(list))
	})

	t.Run("behaviour", func(t *testing.T) {
		t.Parallel()
		st, data := usageStore(t)
		tk := usageSeed(t, st, strings.Repeat("m", 80))
		// The highest bar: machine alerts, a queue, a new version and suspended launches.
		stub := &machineStub{&schedStub{Engine: engine.New(engine.Deps{Store: st, DataDir: data})}}
		stub.set(machineState(2, 2, 0, 0))
		pilot := &held{}
		srv := httptest.NewServer(web.New(web.Deps{Store: st, Engine: stub, DataDir: data, Version: "aaa", Updates: pilot,
			Update: func() string { return "d89c8ebaaaaaaa" }}))
		t.Cleanup(srv.Close)
		drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var err error
			switch q := r.URL.Query(); q.Get("do") {
			case "reading": // a new reading of the second subscription
				var percent int
				if percent, err = strconv.Atoi(q.Get("percent")); err == nil {
					err = st.UpdateQuota(2, store.QuotaUpdate{Status: "allowed", FiveHourUtil: float64(percent) / 100,
						FiveHourResetsAt: time.Now().Add(time.Hour).Unix()})
				}
			case "worst":
				stub.set(machineState(14, 3, 12, 12*time.Minute))
				pilot.set(update.Status{Auto: true, Suspended: true, Waiting: "deux commandes en cours", Phase: update.PhaseWaiting})
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
		}))
		t.Cleanup(drive.Close)
		run(t, "behaviour", srv.URL, drive.URL, "/tickets/"+strconv.FormatInt(tk.ID, 10))
	})
}

func usageStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	data := t.TempDir()
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, data
}

// usageSeed records three subscriptions, the first one exhausted, and a ticket whose spec waits for a decision,
// which it returns.
func usageSeed(t *testing.T, st *store.Store, first string) store.Ticket {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	later := time.Now().Add(3 * time.Hour).Unix()
	for _, c := range []struct {
		name        string
		five, seven float64
	}{{first, 1, 0.74}, {"pro", 0.18, 0.35}, {"équipe", 0, 0}} {
		sub, err := st.CreateSubscription(c.name, "jeton-"+c.name)
		must(err)
		if c.five > 0 {
			must(st.UpdateQuota(sub.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: c.five, FiveHourResetsAt: later,
				SevenDayUtil: c.seven, SevenDayResetsAt: later}))
		}
	}
	must(st.SetExhaustedUntil(1, later))
	p, err := st.CreateProject("newton", "u", "main")
	must(err)
	must(st.SetLaunch(p.ID, "done", "", ""))
	tk, err := st.CreateTicket(p.ID, "feature", "Spec", "Demande.")
	must(err)
	tk, err = st.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State = "specification", "validation" })
	must(err)
	long := strings.Repeat("Un paragraphe de la spec, assez long pour occuper de la place à l'écran.\n\n", 60)
	must(st.PutSection(tk.ID, "spec", long))
	must(st.PutSection(tk.ID, "architecture", long))
	// A defect reported outside the ticket: its address leads to its line on the sheet.
	must(st.PutPart(tk.ID, "spec", long, true, []store.Finding{{Title: "Un défaut", Description: "Constaté ailleurs."}}))
	return tk
}
