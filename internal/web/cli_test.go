package web_test

import (
	"encoding/json"
	"html"
	"strings"
	"testing"
	"time"

	"newton/internal/claudecli"
	"newton/internal/web"
)

type fakeCLI struct {
	status   claudecli.Status
	revision int64
}

func (f *fakeCLI) Status() claudecli.Status { return f.status }
func (f *fakeCLI) Revision() int64          { return f.revision }

// cliSection rend la section « Claude CLI » des réglages avec les dépendances données.
func cliSection(t *testing.T, edit func(*web.Deps)) string {
	t.Helper()
	_, s, fe, data := app(t)
	d := web.Deps{Store: s, Engine: fe, DataDir: data}
	edit(&d)
	body := do(web.New(d), "GET", "/reglages", nil).Body.String()
	i := strings.Index(body, `<section id="cli">`)
	if i < 0 {
		t.Fatal("section absente")
	}
	docker, version := strings.Index(body, `<section id="docker">`), strings.Index(body, `<section id="version">`)
	if docker < 0 || docker > i || version < i {
		t.Fatal("ordre des sections :", docker, i, version)
	}
	return body[i : i+strings.Index(body[i:], "</section>")]
}

func TestCLISectionStates(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 22, 14, 5, 0, 0, time.Local)
	const (
		unknown  = `En service : <span class="muted">inconnue</span>`
		goOn     = "Les agents continuent avec la version en service."
		retry    = "Nouvel essai dans les 2 heures."
		every    = "puis toutes les 2 heures"
		checked  = "Dernière vérification : 22/12 à 14:05"
		okBadge  = `<span class="badge ok">réussie</span>`
		errBadge = `<span class="badge err">échec</span>`
	)
	for name, c := range map[string]struct {
		edit      func(*web.Deps)
		want, not []string
	}{
		"A réussie": {func(d *web.Deps) {
			d.ClaudeCLI = &fakeCLI{status: claudecli.Status{Version: "2.1.356", CheckedAt: at}}
		}, []string{"<code>2.1.356</code>", checked, okBadge, every}, []string{"<pre>", "échec", retry, "en cours</span>"}},
		"B échec": {func(d *web.Deps) {
			d.ClaudeCLI = &fakeCLI{status: claudecli.Status{Version: "2.1.354", CheckedAt: at, Err: "claude update : <b>panne</b>"}}
		}, []string{"<code>2.1.354</code>", checked, errBadge, "<pre>claude update : &lt;b&gt;panne&lt;/b&gt;</pre>", goOn + " " + retry, every},
			[]string{okBadge, "<b>panne"}},
		"C première vérification": {func(d *web.Deps) {
			d.ClaudeCLI = &fakeCLI{status: claudecli.Status{Version: "2.1.354"}}
		}, []string{"<code>2.1.354</code>", "aucune pour l'instant", `<span class="badge t-info">en cours</span>`, every},
			[]string{"<pre>", okBadge, errBadge}},
		"D version illisible": {func(d *web.Deps) {
			d.ClaudeCLI = &fakeCLI{status: claudecli.Status{CheckedAt: at, Err: "claude update : introuvable"}}
		}, []string{unknown, checked, errBadge, "introuvable", retry}, []string{goOn, okBadge}},
		"E instance de test": {func(d *web.Deps) { d.Test = true },
			[]string{unknown, "Instance de test : le vrai CLI n'est jamais mis à jour."},
			[]string{"Dernière vérification", "<pre>", every}},
		"copie de l'audit": {func(d *web.Deps) { d.Test, d.Copy = true, true },
			[]string{unknown, "Copie isolée de l'audit : le CLI n'est pas mis à jour ici."}, []string{"Instance de test", "Dernière vérification"}},
		"sans gardien": {func(*web.Deps) {}, []string{unknown, "Mise à jour indisponible ici."}, []string{"Dernière vérification"}},
	} {
		section := cliSection(t, c.edit)
		// Les apostrophes venues des données sont échappées.
		section = strings.ReplaceAll(section, "&#39;", html.UnescapeString("&#39;"))
		for _, want := range c.want {
			if !strings.Contains(section, want) {
				t.Errorf("%s : %q absent de\n%s", name, want, section)
			}
		}
		for _, not := range append(c.not, "<form", "<button", "<input") {
			if strings.Contains(section, not) {
				t.Errorf("%s : %q présent", name, not)
			}
		}
	}
}

// Un nouveau résultat fait se rafraîchir les pages ouvertes.
func TestCLIResultChangesPageVersion(t *testing.T) {
	t.Parallel()
	_, s, fe, data := app(t)
	cli := &fakeCLI{}
	h := web.New(web.Deps{Store: s, Engine: fe, DataDir: data, ClaudeCLI: cli})
	version := func() (v struct{ V int64 }) {
		if err := json.Unmarshal(do(h, "GET", "/version", nil).Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := version()
	cli.revision++
	if version() == before {
		t.Fatal("le compteur n'a pas changé")
	}
}
