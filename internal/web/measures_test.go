package web_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

func ip(n int64) *int64 { return &n }
func ii(n int) *int     { return &n }

// noMeasures vérifie que la page d'une fiche ne montre rien des mesures des commandes.
func noMeasures(t *testing.T, h http.Handler, url string, commands ...string) {
	t.Helper()
	rec := do(h, "GET", url, nil)
	if rec.Code != 200 {
		t.Fatalf("%s : code %d", url, rec.Code)
	}
	body := main(t, rec.Body.String())
	for _, no := range append([]string{"Mesures des commandes", `id="mesures"`, "run-meas", "aucune commande", "Aucune commande mesurée"}, commands...) {
		if strings.Contains(body, no) {
			t.Errorf("%s : %q ne doit plus apparaître", url, no)
		}
	}
}

// La fiche ne liste plus les commandes, qu'elles aient été mesurées ou non.
func TestSheetHidesMeasures(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.CreateSubscription("perso", "tok")
	r1, _ := s.StartRun(tk.ID, 1, "developpeur", "opus")

	// Aucune commande mesurée.
	noMeasures(t, h, "/tickets/1")

	s.StartRun(tk.ID, 1, "testeur", "opus")
	for _, m := range []store.CommandMeasure{
		{RunID: r1.ID, Command: "go test ./...", StartedAt: time.Now(), DurationMS: 18400, PeakBytes: ip(412 << 20), CPUMS: ip(31200), OOMKills: ii(0)},
		{RunID: r1.ID, Command: "go run gros.go", StartedAt: time.Now(), DurationMS: 3200, PeakBytes: ip(2048 << 20), CPUMS: ip(2900), OOMKills: ii(2)},
	} {
		if err := s.AddCommandMeasure(m); err != nil {
			t.Fatal(err)
		}
	}
	noMeasures(t, h, "/tickets/1", "go test ./...", "go run gros.go")
}

// Sans exécution, pas de section.
func TestSheetWithoutRunsHasNoMeasures(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	sheet(t, s)
	if body := main(t, do(h, "GET", "/tickets/1", nil).Body.String()); strings.Contains(body, "Mesures des commandes") {
		t.Fatal("section inattendue")
	}
}

// La section est absente quel que soit l'onglet ouvert.
func TestMeasuresHiddenOnEveryTab(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.CreateSubscription("perso", "tok")
	r, _ := s.StartRun(tk.ID, 1, "developpeur", "opus")
	if err := s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: "make essai-unique", StartedAt: time.Now(), DurationMS: 1}); err != nil {
		t.Fatal(err)
	}
	s.PutSection(tk.ID, "spec", "x")
	for _, part := range []string{"", "spec", "design", "architecture", "developpement", "revue", "recette"} {
		url := "/tickets/1"
		if part != "" {
			url += "?partie=" + part
		}
		noMeasures(t, h, url, "make essai-unique")
	}
}

// Afficher la fiche ne lit plus les mesures en base : elle s'affiche même sans leur table.
func TestSheetDoesNotReadMeasures(t *testing.T) {
	t.Parallel()
	h, s, db := mesApp(t)
	tk := sheet(t, s)
	s.CreateSubscription("perso", "tok")
	if _, err := s.StartRun(tk.ID, 1, "developpeur", "opus"); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `ALTER TABLE command_measures RENAME TO command_measures_absente`)
	if rec := do(h, "GET", "/tickets/1", nil); rec.Code != 200 {
		t.Fatalf("code %d : %s", rec.Code, rec.Body.String())
	}
}
