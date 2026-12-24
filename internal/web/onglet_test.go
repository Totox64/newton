package web_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/web"
)

// versionOf lit le compteur de changements servi par /version.
func versionOf(t *testing.T, h http.Handler) int64 {
	t.Helper()
	var v struct{ V int64 }
	if err := json.Unmarshal(do(h, "GET", "/version", nil).Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v.V
}

// Le compteur de la base repart de zéro à chaque ouverture : sans marque du démarrage, un onglet pourrait retrouver
// après un redémarrage la valeur qu'il connaît, et ne jamais relire la page.
func TestVersionDiffersAfterRestart(t *testing.T) {
	t.Parallel()
	_, s, fe, data := app(t)
	start := func() http.Handler { return web.New(web.Deps{Store: s, Engine: fe, DataDir: data}) }
	first := start()
	time.Sleep(5 * time.Millisecond)
	second := start()
	a := versionOf(t, first)
	if b := versionOf(t, second); b == a {
		t.Fatal("un nouveau démarrage garde le même compteur :", a)
	}
	if b := versionOf(t, first); b != a {
		t.Fatal("le compteur bouge sans écriture :", a, b)
	}
}

// Une page d'une version ne doit jamais tourner avec le script ou les styles d'une autre gardés en cache.
func TestStaticFilesNeverFromAnotherVersion(t *testing.T) {
	t.Parallel()
	_, s, fe, data := app(t)
	for _, commit := range []string{"aaa", "bbb"} {
		h := web.New(web.Deps{Store: s, Engine: fe, DataDir: data, Version: commit})
		body := do(h, "GET", "/projets", nil).Body.String()
		for _, file := range []string{"/static/newton.js", "/static/newton.css"} {
			if !strings.Contains(body, `"`+file+`?v=`+commit+`"`) {
				t.Errorf("version %s : la page ne date pas %s", commit, file)
			}
			rec := do(h, "GET", file+"?v="+commit, nil)
			if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s : %d, Cache-Control %q", file, rec.Code, rec.Header().Get("Cache-Control"))
			}
		}
	}
}

var mainContent = regexp.MustCompile(`(?s)<main[^>]*>(.*)</main>`)

// Un script qui relit la page sans se déclarer est celui d'une version antérieure : il insère <main> tel quel, qui ne
// doit donc contenir que la demande de rechargement.
func TestOldScriptIsToldToReload(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	s.SetLaunch(p.ID, "done", "", "")
	if _, err := s.CreateTicket(p.ID, "bug", "t", "d"); err != nil {
		t.Fatal(err)
	}
	get := func(path string, headers ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "127.0.0.1:7777"
		for i := 0; i < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for _, path := range []string{"/projets", "/projets/1", "/a-traiter", "/reglages", "/mesures", "/tickets/1", "/tickets/1?partie=spec", "/tickets/1/journal"} {
		full := get(path).Body.String()
		old := get(path, "Sec-Fetch-Dest", "empty")
		body := old.Body.String()
		at := bodyPath.FindStringSubmatch(body)
		main := mainContent.FindStringSubmatch(body)
		if old.Code != 200 || at == nil || main == nil || !strings.Contains(body, `<header class="bar">`) || !strings.Contains(body, `data-version="`) {
			t.Errorf("%s : page incomplète pour un ancien script : %d %s", path, old.Code, body)
			continue
		}
		reload := `<meta http-equiv="refresh" content="0;url=` + at[1] + `">`
		if strings.TrimSpace(main[1]) != reload {
			t.Errorf("%s : <main> = %q, attendu %q", path, strings.TrimSpace(main[1]), reload)
		}
		for name, headers := range map[string][]string{
			"script à jour": {"Sec-Fetch-Dest", "empty", "X-Newton-Direct", "1"},
			"navigation":    {"Sec-Fetch-Dest", "document"},
			"sans en-tête":  nil,
		} {
			got := get(path, headers...).Body.String()
			if strings.Contains(got, `http-equiv="refresh"`) || len(mainContent.FindString(got)) != len(mainContent.FindString(full)) {
				t.Errorf("%s, %s : la page complète est attendue", path, name)
			}
		}
	}
	if rec := get("/tickets/99", "Sec-Fetch-Dest", "empty"); rec.Code != 404 {
		t.Error("ticket inexistant :", rec.Code)
	}
}
