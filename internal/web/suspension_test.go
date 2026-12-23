package web_test

import (
	"net/url"
	"strings"
	"testing"

	"newton/internal/store"
	"newton/internal/update"
	"newton/internal/web"
)

const resumePath = "/reglages/maj/reprendre"

func TestResumeRouteReturnsWhereTheUserWas(t *testing.T) {
	f := &fakeUpdates{}
	_, _, h := versionPage(t, func(d *web.Deps) { d.Updates = f })
	for back, want := range map[string]string{
		"/tickets/1?partie=design": "/tickets/1?partie=design",
		"/projets/1":               "/projets/1",
		"":                         "/reglages#version",
		"https://exemple.org/":     "/reglages#version",
		"//exemple.org/":           "/reglages#version",
	} {
		w := do(h, "POST", resumePath, url.Values{"retour": {back}})
		if w.Code != 303 || w.Header().Get("Location") != want {
			t.Error(back, w.Code, w.Header().Get("Location"))
		}
	}
	if f.resumes != 5 {
		t.Fatal(f.resumes)
	}
}

func TestResumeRouteWithoutPilot(t *testing.T) {
	_, _, h := versionPage(t, func(*web.Deps) {})
	if w := do(h, "POST", resumePath, nil); w.Code != 422 {
		t.Fatal(w.Code)
	}
}

func TestResumeIsRecordedOnce(t *testing.T) {
	sink := &memSink{}
	_, s, fe, data := app(t)
	h := web.New(web.Deps{Store: s, Engine: fe, DataDir: data, Updates: &fakeUpdates{}, Usage: sink})
	doAs(h, "POST", resumePath+"?_u=0123456789abcdef.4.2.kanban", nil, nav)
	rows := sink.all()
	if len(rows) != 1 || rows[0].Action != store.ActReprendreLancements || rows[0].Screen != store.ScreenKanban ||
		rows[0].Result != store.UsageAcceptee {
		t.Fatalf("%+v", rows)
	}
}

func TestSuspensionBannerOnEveryPage(t *testing.T) {
	f := &fakeUpdates{}
	_, s, fe, data := app(t)
	h := web.New(web.Deps{Store: s, Engine: fe, DataDir: data, Updates: f})
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	pid, tid := itoa(p.ID), itoa(tk.ID)
	pages := map[string]string{ // page, then the address it goes back to
		"/a-traiter": "/a-traiter", "/projets": "/projets", "/projets/" + pid: "/projets/" + pid,
		"/tickets/" + tid + "?partie=design": "/tickets/" + tid + "?partie=design", "/tickets/" + tid + "/journal": "/tickets/" + tid + "/journal",
		"/mesures": "/mesures?axe=projet&periode=7j", "/reglages": "/reglages",
	}
	f.status = update.Status{Phase: update.PhaseWaiting, Waiting: "2 agents en cours, 1 commande en attente."}
	for page := range pages {
		if body := getPage(h, page).Body.String(); strings.Contains(body, `class="susp"`) {
			t.Error(page, "bandeau hors suspension")
		}
	}
	f.status.Suspended = true
	for page, back := range pages {
		body := getPage(h, page).Body.String()
		header := body[strings.Index(body, `<header class="bar">`):strings.Index(body, "</header>")]
		for _, want := range []string{`<div class="susp" role="status">`, "<b>⏸ Lancements suspendus pour une mise à jour.</b>",
			"Newton attend encore : 2 agents en cours, 1 commande en attente.", `action="/reglages/maj/reprendre"`,
			`<button class="quiet">Reprendre les lancements</button>`, `name="retour" value="` + strings.ReplaceAll(back, "&", "&amp;")} {
			if !strings.Contains(header, want) {
				t.Errorf("%s : %q absent de\n%s", page, want, header)
			}
		}
	}

	f.status.Waiting = ""
	if body := getPage(h, "/projets").Body.String(); strings.Contains(body, "Newton attend encore") || !strings.Contains(body, "Reprendre les lancements") {
		t.Error("sans compteur")
	}
	for _, phase := range []string{update.PhaseBuilding, update.PhaseStopping} {
		f.status.Phase = phase
		body := getPage(h, "/projets").Body.String()
		if !strings.Contains(body, "Construction de la nouvelle version ; les lancements reprendront ensuite.") ||
			strings.Contains(body, "Reprendre les lancements") {
			t.Error(phase, body)
		}
	}
}

func TestVersionSectionWhenSuspended(t *testing.T) {
	st := update.Status{Auto: true, Newer: "9e1f7a2bbbb", Phase: update.PhaseWaiting, Target: "9e1f7a2bbbb",
		Waiting: "2 agents en cours.", Suspended: true}
	page, _, _ := versionPage(t, func(d *web.Deps) { d.Updates = &fakeUpdates{status: st} })
	for _, want := range []string{`<span class="badge pause">lancements suspendus</span>`,
		"Les lancements sont suspendus : la mise à jour attend depuis plus de 10 minutes. Newton attend encore : 2 agents en cours.",
		`action="/reglages/maj/reprendre"`, `<button class="quiet">Reprendre les lancements</button>`,
		"Les agents en cours vont à leur terme. Après la reprise, la mise à jour reste en attente ; les lancements seront de nouveau suspendus au bout de 10 minutes sans moment calme.",
		"disabled>Mise à jour demandée</button>"} {
		if !strings.Contains(page, want) {
			t.Errorf("%q absent de\n%s", want, page)
		}
	}
	for _, not := range []string{"en attente d'un moment calme", `<p class="muted">2 agents en cours.</p>`} {
		if strings.Contains(page, not) {
			t.Errorf("%q présent dans\n%s", not, page)
		}
	}

	st.Waiting = ""
	page, _, _ = versionPage(t, func(d *web.Deps) { d.Updates = &fakeUpdates{status: st} })
	if strings.Contains(page, "Newton attend encore") {
		t.Error("sans compteur", page)
	}
	st.Phase = update.PhaseBuilding
	page, _, _ = versionPage(t, func(d *web.Deps) { d.Updates = &fakeUpdates{status: st} })
	if strings.Contains(page, "Reprendre les lancements") || strings.Contains(page, "lancements suspendus") {
		t.Error("construction", page)
	}
}
