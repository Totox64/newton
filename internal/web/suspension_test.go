package web_test

import (
	"net/url"
	"testing"

	"newton/internal/store"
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
