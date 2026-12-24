package web_test

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/update"
	"newton/internal/web"
)

type fakeUpdates struct {
	status    update.Status
	auto      []bool
	requests  int
	err       error
	revisions int64
	resumes   int
	forced    []string
}

func (f *fakeUpdates) Status() (update.Status, error) { return f.status, nil }
func (f *fakeUpdates) SetAuto(on bool) error          { f.auto = append(f.auto, on); return f.err }
func (f *fakeUpdates) Request() error                 { f.requests++; return f.err }
func (f *fakeUpdates) Resume()                        { f.resumes++ }
func (f *fakeUpdates) Force(commit string) error {
	if commit == "" || commit != f.status.Confirm {
		return errors.New("Aucune confirmation n'est attendue pour ce commit : recharge la page.")
	}
	f.forced = append(f.forced, commit)
	return nil
}
func (f *fakeUpdates) Revision() int64 { return f.revisions }

// versionPage rend la section « Version » des réglages avec les dépendances données.
func versionPage(t *testing.T, edit func(*web.Deps)) (string, *store.Store, http.Handler) {
	t.Helper()
	_, s, fe, data := app(t)
	d := web.Deps{Store: s, Engine: fe, DataDir: data, Version: "4c359b0aaaaaaa"}
	edit(&d)
	h := web.New(d)
	body := do(h, "GET", "/reglages", nil).Body.String()
	i := strings.Index(body, `<section id="version">`)
	if i < 0 {
		t.Fatal("section absente")
	}
	return body[i : i+strings.Index(body[i:], "</section>")], s, h
}

func TestVersionSectionStates(t *testing.T) {
	t.Parallel()
	ok := &store.Update{Commit: "9e1f7a2bbbb", From: "4c359b0", OK: true, At: time.Date(2026, 12, 22, 14, 5, 0, 0, time.Local)}
	rolled := &store.Update{Commit: "9e1f7a2bbbb", From: "4c359b0aaaa", Stage: store.StageControle, Error: "41 tickets attendus, 0 retrouvés",
		RolledBack: true, TicketID: 31, At: ok.At}
	built := &store.Update{Commit: "9e1f7a2bbbb", Stage: store.StageConstruction, Error: "undefined: <x>", TicketID: 31, At: ok.At}
	orphan := *rolled
	orphan.TicketID = 0
	const (
		on       = `aria-checked="true"`
		off      = `aria-checked="false"`
		button   = `>Mettre à jour maintenant</button>`
		asked    = `disabled>Mise à jour demandée</button>`
		running  = `disabled>Mise à jour en cours</button>`
		inactive = `disabled>Mettre à jour maintenant</button>`
	)
	for name, c := range map[string]struct {
		status    update.Status
		want, not []string
	}{
		"sans lanceur": {update.Status{Unavailable: "Démarré sans le lanceur : voir le README.", Newer: "9e1f7a2bbbb"},
			[]string{"indisponible", "voir le README", off, `role="switch" aria-checked="false" disabled`, inactive, "est sur main", "git switch main"}, nil},
		"coupée, nouvelle version": {update.Status{Newer: "9e1f7a2bbbb"}, []string{off, "<code>9e1f7a2</code> est sur main", `<button>Mettre à jour maintenant</button>`},
			[]string{"indisponible", "git switch", "disabled", "Dernière mise à jour"}},
		"activée, à jour": {update.Status{Auto: true, Last: ok}, []string{on, inactive, "Dernière mise à jour", "réussie", "<code>9e1f7a2</code> · 22/12 à 14:05"},
			[]string{"est sur main", "retour arrière"}},
		"attend le calme": {update.Status{Auto: true, Newer: "9e1f7a2bbbb", Phase: update.PhaseWaiting, Target: "9e1f7a2bbbb", Waiting: "2 agents en cours."},
			[]string{"en attente d'un moment calme", "2 agents en cours.", asked}, []string{button}},
		"construction": {update.Status{Auto: true, Newer: "9e1f7a2bbbb", Phase: update.PhaseBuilding, Target: "9e1f7a2bbbb"},
			[]string{"en cours", "Vers <code>9e1f7a2</code>", `<li class="now">Construction</li>`, `<li class="">Arrêt</li>`, running}, []string{"est sur main"}},
		"arrêt": {update.Status{Newer: "9e1f7a2bbbb", Phase: update.PhaseStopping, Target: "9e1f7a2bbbb"},
			[]string{`<li class="done">Construction</li>`, `<li class="now">Arrêt</li>`, `<li class="">Confirmation</li>`, running}, nil},
		"échec de construction": {update.Status{Auto: true, Newer: "9e1f7a2bbbb", NewerFailed: true, Last: built},
			[]string{"déjà en échec", ">Réessayer cette version</button>", "étape <b>construction</b>", "undefined: &lt;x&gt;", `<a href="/tickets/31">Ticket de bug #31</a>`},
			[]string{"retour arrière", "disabled"}},
		"retour arrière": {update.Status{Auto: true, Newer: "9e1f7a2bbbb", NewerFailed: true, Last: rolled},
			[]string{"étape <b>contrôle de bon fonctionnement</b>", "41 tickets attendus", "retour arrière</span> vers <code>4c359b0</code> et sa base", "Ticket de bug #31"}, nil},
		"sans projet Newton": {update.Status{Last: &orphan}, []string{"aucun projet Newton, pas de ticket"}, []string{"Ticket de bug"}},
		"tête rouge, cible plus ancienne": {update.Status{Auto: true, Newer: "9e1f7a2bbbb", HeadCI: update.CIRed, CILink: "https://ci/9", Goal: "1111111bbbb"},
			[]string{`<code>9e1f7a2</code> est sur main`, `CI rouge</span>`, "n'est pas installée", `<a href="https://ci/9"`, "Voir la CI", "Sera installée : <code>1111111</code>", button},
			[]string{"Installer quand même", "en attente de la CI"}},
		"tête en cours": {update.Status{Auto: true, Newer: "9e1f7a2bbbb", HeadCI: update.CIRunning, CILink: "https://ci/9"},
			[]string{`CI en cours</span>`, "en attente de la CI", "Voir la CI", button}, []string{"moment calme", "Sera installée", "Installer quand même", "n'est pas installée"}},
		"coupée, tête en cours": {update.Status{Newer: "9e1f7a2bbbb", HeadCI: update.CIRunning},
			[]string{`CI en cours</span>`, button}, []string{"en attente de la CI", "Voir la CI"}},
		"demande en attente de la CI": {update.Status{Newer: "9e1f7a2bbbb", HeadCI: update.CIRunning, Phase: update.PhaseCI},
			[]string{"en attente de la CI", asked}, []string{"moment calme", button}},
		"attend le calme, tête rouge": {update.Status{Auto: true, Newer: "9e1f7a2bbbb", HeadCI: update.CIRed, Goal: "1111111bbbb", Phase: update.PhaseWaiting, Target: "1111111bbbb"},
			[]string{"en attente d'un moment calme", "Sera installée : <code>1111111</code>", asked}, []string{"en attente de la CI"}},
		"confirmation, rouge": {update.Status{Newer: "9e1f7a2bbbb", HeadCI: update.CIRed, Confirm: "9e1f7a2bbbb", Dropped: true, CILink: "https://ci/9"},
			[]string{`<details id="forcer-9e1f7a2bbbb">`, "<summary>Mettre à jour maintenant</summary>", `action="/reglages/maj/forcer"`,
				`name="commit" value="9e1f7a2bbbb"`, "Installer quand même", "La CI de <code>9e1f7a2</code> est rouge", "Demande abandonnée"},
			[]string{button, "/reglages/maj/lancer"}},
		"confirmation, illisible": {update.Status{Newer: "9e1f7a2bbbb", HeadCI: update.CIUnreadable, CIReason: "gh introuvable", Confirm: "9e1f7a2bbbb", Phase: update.PhaseCI},
			[]string{`CI illisible</span>`, "gh introuvable", "La CI de <code>9e1f7a2</code> est illisible", "Installer quand même"}, []string{"Voir la CI"}},
		"confirmation, sans contrôle": {update.Status{Newer: "9e1f7a2bbbb", HeadCI: update.CINone, Confirm: "9e1f7a2bbbb"},
			[]string{`sans contrôle</span>`, "n'a aucun contrôle", "Installer quand même"}, nil},
		"cible déjà en échec": {update.Status{Auto: true, Newer: "9e1f7a2bbbb", HeadCI: update.CIRed, Goal: "1111111bbbb", GoalFailed: true},
			[]string{">Réessayer cette version</button>", "<code>1111111</code>, déjà en échec"}, []string{"Sera installée"}},
		"reportée": {update.Status{Auto: true, Newer: "9e1f7a2bbbb", Postponed: "Dépôt distant injoignable."}, []string{"reportée</span> Dépôt distant injoignable.", `<button>Mettre à jour maintenant</button>`}, nil},
	} {
		page, _, _ := versionPage(t, func(d *web.Deps) { d.Updates = &fakeUpdates{status: c.status} })
		if !strings.Contains(page, "En service : <code>4c359b0</code>") {
			t.Error(name, "version en service absente")
		}
		for _, want := range c.want {
			if !strings.Contains(page, want) {
				t.Errorf("%s : %q absent de\n%s", name, want, page)
			}
		}
		for _, not := range c.not {
			if strings.Contains(page, not) {
				t.Errorf("%s : %q présent dans\n%s", name, not, page)
			}
		}
	}
}

// Sur la copie de l'audit et sans pilote, rien n'est actionnable.
func TestVersionSectionWithoutPilot(t *testing.T) {
	t.Parallel()
	for copied, want := range map[bool]string{true: "Copie isolée de l&#39;audit.", false: "Démarré sans le lanceur"} {
		page, _, h := versionPage(t, func(d *web.Deps) { d.Copy = copied })
		if !strings.Contains(page, want) || !strings.Contains(page, "indisponible") || strings.Count(page, "disabled") != 2 {
			t.Error(copied, page)
		}
		for _, path := range []string{"/reglages/maj", "/reglages/maj/lancer"} {
			if w := do(h, "POST", path, url.Values{"on": {"1"}}); w.Code != 422 {
				t.Error(path, w.Code)
			}
		}
	}
}

func TestUpdateActions(t *testing.T) {
	t.Parallel()
	f := &fakeUpdates{}
	_, _, h := versionPage(t, func(d *web.Deps) { d.Updates = f })
	for _, c := range []struct {
		path, on string
	}{{"/reglages/maj", "1"}, {"/reglages/maj", "0"}, {"/reglages/maj/lancer", ""}} {
		if w := do(h, "POST", c.path, url.Values{"on": {c.on}}); w.Code != 303 || w.Header().Get("Location") != "/reglages#version" {
			t.Fatal(c, w.Code, w.Body)
		}
	}
	if len(f.auto) != 2 || !f.auto[0] || f.auto[1] || f.requests != 1 {
		t.Fatal(f.auto, f.requests)
	}
	f.err = errors.New("Newton est à jour.")
	if w := do(h, "POST", "/reglages/maj/lancer", nil); w.Code != 422 || !strings.Contains(w.Body.String(), "Newton est à jour.") {
		t.Fatal(w.Code)
	}
}

func TestForceUpdate(t *testing.T) {
	t.Parallel()
	f := &fakeUpdates{status: update.Status{Newer: "9e1f7a2bbbb", HeadCI: update.CIRed, Confirm: "9e1f7a2bbbb"}}
	_, _, h := versionPage(t, func(d *web.Deps) { d.Updates = f })
	for _, commit := range []string{"", "1111111bbbb"} {
		if w := do(h, "POST", "/reglages/maj/forcer", url.Values{"commit": {commit}}); w.Code != 422 {
			t.Fatal(commit, w.Code)
		}
	}
	w := do(h, "POST", "/reglages/maj/forcer", url.Values{"commit": {"9e1f7a2bbbb"}})
	if w.Code != 303 || w.Header().Get("Location") != "/reglages#version" || len(f.forced) != 1 {
		t.Fatal(w.Code, f.forced)
	}
}

// La page dit à son script la version en service et si une mise à jour est en cours ; le compteur suit le pilote.
func TestVersionEndpointAndBanner(t *testing.T) {
	t.Parallel()
	f := &fakeUpdates{}
	control := false
	_, _, h := versionPage(t, func(d *web.Deps) { d.Updates, d.Control = f, func() bool { return control } })
	get := func() string { return do(h, "GET", "/version", nil).Body.String() }
	first := get()
	if !strings.Contains(first, `"commit":"4c359b0aaaaaaa"`) || !strings.Contains(first, `"maj":false`) || !strings.Contains(first, `"controle":false`) {
		t.Fatal(first)
	}
	f.revisions, f.status.Phase = 1, update.PhaseStopping
	if second := get(); second == first || !strings.Contains(second, `"maj":true`) {
		t.Fatal(second)
	}
	page := do(h, "GET", "/projets", nil).Body.String()
	if !strings.Contains(page, `data-commit="4c359b0aaaaaaa"`) || strings.Contains(page, `class="maint"`) {
		t.Fatal(page)
	}
	control = true
	f.status = update.Status{}
	page = do(h, "GET", "/projets", nil).Body.String()
	if !strings.Contains(page, `<p class="maint" role="status">Contrôle en cours : actions suspendues.</p>`) {
		t.Fatal(page)
	}
	body := do(h, "GET", "/reglages", nil).Body.String()
	for _, want := range []string{`<li class="now">Contrôle</li>`, `<li class="done">Démarrage</li>`, "disabled>Mise à jour en cours</button>"} {
		if !strings.Contains(body, want) {
			t.Error(want)
		}
	}
	if w := do(h, "POST", "/reglages/maj/lancer", nil); w.Code != 503 || f.requests != 0 {
		t.Fatal(w.Code)
	}
}
