package web_test

import (
	"encoding/json"
	"net/http"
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
