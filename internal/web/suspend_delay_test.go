package web_test

import (
	"html"
	"net/url"
	"strings"
	"testing"
	"time"

	"newton/internal/mesures"
	"newton/internal/store"
	"newton/internal/update"
	"newton/internal/web"
)

const (
	delayPath  = "/reglages/maj/delai"
	delayError = "Indique un nombre entier d'heures, de 0 à 24."
)

func TestSuspendDelayIsSaved(t *testing.T) {
	t.Parallel()
	page, s, h := versionPage(t, func(*web.Deps) {})
	for _, want := range []string{"<h3>Suspension des lancements</h3>", `action="/reglages/maj/delai" novalidate`,
		`name="delai" type="number" min="0" max="24" step="1" required value="3"`, `<button class="quiet">Enregistrer</button>`} {
		if !strings.Contains(page, want) {
			t.Errorf("%q absent de\n%s", want, page)
		}
	}
	for value, notice := range map[string]string{
		"0":  "Enregistré : pas de délai entre deux suspensions.",
		"1":  "Enregistré : 1 heure entre deux suspensions.",
		"12": "Enregistré : 12 heures entre deux suspensions.",
		"24": "Enregistré : 24 heures entre deux suspensions.",
	} {
		w := do(h, "POST", delayPath, url.Values{"delai": {value}})
		if w.Code != 200 || !strings.Contains(w.Body.String(), notice) || !strings.Contains(w.Body.String(), `required value="`+value+`"`) {
			t.Fatal(value, w.Code, w.Body)
		}
		if n, err := s.SuspendDelay(); err != nil || itoa(int64(n)) != value {
			t.Fatal(value, n, err)
		}
	}
}

func TestSuspendDelayIsRefused(t *testing.T) {
	t.Parallel()
	_, s, h := versionPage(t, func(*web.Deps) {})
	if err := s.SetSuspendDelay(5); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "-1", "25", "2.5", "abc"} {
		w := do(h, "POST", delayPath, url.Values{"delai": {value}})
		body := html.UnescapeString(w.Body.String())
		for _, want := range []string{`<p class="err" id="delai-err">` + delayError + `</p>`, `aria-invalid="true" aria-describedby="delai-err"`,
			`required value="` + value + `"`, delayError + " Le réglage précédent (5) reste en place."} {
			if w.Code != 422 || !strings.Contains(body, want) {
				t.Fatalf("%q : %d, %q absent de\n%s", value, w.Code, want, body)
			}
		}
		if n, _ := s.SuspendDelay(); n != 5 {
			t.Fatal(value, n)
		}
	}
}

// The setting stays usable when the automatic update is off or impossible.
func TestSuspendDelayWithPilotSwitchedOff(t *testing.T) {
	t.Parallel()
	for _, st := range []update.Status{{}, {Unavailable: "Instance de test."}} {
		page, _, _ := versionPage(t, func(d *web.Deps) { d.Updates = &fakeUpdates{status: st} })
		i := strings.Index(page, delayPath)
		if i < 0 || strings.Contains(page[i:], "disabled>Enregistrer") {
			t.Fatal(st, page)
		}
	}
}

func TestSuspendDelayIsRecordedOnce(t *testing.T) {
	t.Parallel()
	sink := &memSink{}
	_, s, fe, data := app(t)
	h := web.New(web.Deps{Store: s, Engine: fe, DataDir: data, Usage: sink})
	doAs(h, "POST", delayPath+"?_u=0123456789abcdef.4.2.reglages", url.Values{"delai": {"4"}}, nav)
	rows := sink.all()
	if len(rows) != 1 || rows[0].Action != store.ActReglerMajAuto || rows[0].Screen != store.ScreenReglages {
		t.Fatalf("%+v", rows)
	}
}

func TestVersionSectionDuringTheDelay(t *testing.T) {
	t.Parallel()
	ready := update.Status{Auto: true, Newer: "9e1f7a2bbbb", Phase: update.PhaseWaiting, Target: "1111111bbbb", Waiting: "2 agents en cours.",
		SuspendFrom: time.Date(2026, 12, 25, 17, 12, 0, 0, time.Local)}
	const message = `<p class="msg">La version <code>1111111</code> est prête. Newton pourra suspendre les lancements <b>à partir du 25/12 à 17:12</b> pour l'installer. Elle s'installera plus tôt si un moment calme se présente.</p>`
	section := func(st update.Status) string {
		page, _, _ := versionPage(t, func(d *web.Deps) { d.Updates = &fakeUpdates{status: st} })
		return page
	}
	page := section(ready)
	for _, want := range []string{message, "en attente d'un moment calme", "2 agents en cours.", "disabled>Mise à jour demandée</button>"} {
		if !strings.Contains(page, want) {
			t.Errorf("%q absent de\n%s", want, page)
		}
	}
	for name, edit := range map[string]func(*update.Status){
		"sans échéance": func(st *update.Status) { st.SuspendFrom = time.Time{} },
		"suspendu":      func(st *update.Status) { st.Suspended = true },
		"rien n'attend": func(st *update.Status) { st.Phase = "" },
		"construction":  func(st *update.Status) { st.Phase = update.PhaseBuilding },
	} {
		st := ready
		edit(&st)
		if page := section(st); strings.Contains(page, "est prête") {
			t.Error(name, page)
		}
	}
	page, _, _ = versionPage(t, func(d *web.Deps) {
		d.Updates, d.Control = &fakeUpdates{status: ready}, func() bool { return true }
	})
	if strings.Contains(page, "est prête") {
		t.Error("contrôle", page)
	}
}

func TestSuspensionEventsInTheTechnicalJournal(t *testing.T) {
	t.Parallel()
	_, s, h := versionPage(t, func(*web.Deps) {})
	for kind, message := range map[string]string{
		store.EventSuspensionDebut: "La mise à jour vers a1b2c3d attend un moment calme.",
		store.EventSuspensionFin:   "Lancements repris : la mise à jour vers a1b2c3d part.",
	} {
		if err := s.AddEvent(store.Event{Kind: kind, Message: message}); err != nil {
			t.Fatal(err)
		}
	}
	page := getPage(h, "/mesures/technique").Body.String()
	for _, want := range []string{`<span class="badge t-warn">Lancements suspendus</span>`, `<span class="badge t-info">Fin de suspension</span>`,
		"La mise à jour vers a1b2c3d attend un moment calme.", "Lancements repris : la mise à jour vers a1b2c3d part."} {
		if !strings.Contains(page, want) {
			t.Errorf("%q absent de\n%s", want, page)
		}
	}
	out, msg, code := mesures.Answer(s, []string{"journal"}, mesures.Caller{}, time.Now().Add(time.Minute))
	if code != mesures.CodeOK || !strings.Contains(out, store.EventSuspensionDebut) || !strings.Contains(out, store.EventSuspensionFin) {
		t.Fatal(code, msg, out)
	}
}
