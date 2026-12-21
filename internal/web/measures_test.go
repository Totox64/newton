package web_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

func ip(n int64) *int64 { return &n }
func ii(n int) *int     { return &n }

// Critères 23 à 28 : la section des mesures de la fiche.
func TestSheetShowsMeasures(t *testing.T) {
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.CreateSubscription("perso", "tok")
	r1, _ := s.StartRun(tk.ID, 1, "developpeur", "opus")
	r2, _ := s.StartRun(tk.ID, 1, "testeur", "opus")
	r3, _ := s.StartRun(tk.ID, 1, "relecteur", "opus")
	t0 := time.Now().Add(-time.Hour)
	add := func(m store.CommandMeasure) {
		t.Helper()
		if err := s.AddCommandMeasure(m); err != nil {
			t.Fatal(err)
		}
	}
	add(store.CommandMeasure{RunID: r1.ID, Command: "go test ./...", StartedAt: t0, DurationMS: 18400, PeakBytes: ip(412 << 20), CPUMS: ip(31200), OOMKills: ii(0)})
	add(store.CommandMeasure{RunID: r1.ID, Command: "git status", StartedAt: t0.Add(time.Second), DurationMS: 100, PeakBytes: ip(9 << 20), CPUMS: ip(0), OOMKills: ii(0)})
	add(store.CommandMeasure{RunID: r1.ID, Command: "go run gros.go", StartedAt: t0.Add(2 * time.Second), DurationMS: 3200, PeakBytes: ip(2048 << 20), CPUMS: ip(2900), OOMKills: ii(2)})
	add(store.CommandMeasure{RunID: r2.ID, Command: "<script>alert(1)</script>\nsecond ligne", StartedAt: t0, DurationMS: 42000})

	body := main(t, do(h, "GET", "/tickets/1", nil).Body.String())
	if !strings.Contains(body, "Mesures des commandes") {
		t.Fatal("section absente")
	}
	// Ordre chronologique des exécutions, premier bloc ouvert, les autres repliés.
	iDev, iTest, iRev := strings.Index(body, "<b>Développeur</b>"), strings.Index(body, "<b>Testeur</b>"), strings.Index(body, "<b>Relecteur</b>")
	if !(iDev > 0 && iDev < iTest && iTest < iRev) {
		t.Fatalf("ordre %d %d %d", iDev, iTest, iRev)
	}
	if got := strings.Count(body, `<details class="run-meas" open>`); got != 1 || !strings.Contains(body, `<details class="run-meas" open>`) {
		t.Fatalf("%d blocs ouverts", got)
	}
	if strings.Index(body, `<details class="run-meas" open>`) > iDev {
		t.Fatal("le premier bloc doit être ouvert")
	}
	// Commandes dans l'ordre chronologique, valeurs formatées.
	a, b, c := strings.Index(body, "go test ./..."), strings.Index(body, "git status"), strings.Index(body, "go run gros.go")
	if !(a > 0 && a < b && b < c) {
		t.Fatalf("ordre des commandes %d %d %d", a, b, c)
	}
	for _, want := range []string{"18,4 s", "412 Mo", "31,2 s", "2 048 Mo", "3 commandes"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
	// Arrêt forcé : ligne teintée, badge dans la cellule et dans le résumé.
	if strings.Count(body, `<tr class="killed">`) != 1 || !strings.Contains(body, "arrêté ×2") || !strings.Contains(body, "arrêt forcé ×2") {
		t.Fatal("arrêt forcé non repérable")
	}
	// Valeur inconnue : « inconnu », jamais zéro, et le badge « durée seule » sur ce bloc seul.
	rows := regexp.MustCompile(`(?s)<tr[^>]*>.*?</tr>`).FindAllString(body, -1)
	var unk string
	for _, r := range rows {
		if strings.Contains(r, "second ligne") {
			unk = r
		}
	}
	if strings.Count(unk, "inconnu") != 3 || regexp.MustCompile(`<td class="n">0</td>`).MatchString(unk) {
		t.Fatalf("ligne à valeurs inconnues : %s", unk)
	}
	if strings.Count(body, "durée seule</span>") != 1 {
		t.Fatal("badge « durée seule » attendu une fois")
	}
	// Exécution sans mesure : la phrase, pas de tableau vide.
	if !strings.Contains(body, "Aucune commande mesurée pendant cette exécution.") {
		t.Fatal("phrase absente")
	}
	// Texte échappé, dans pre.cmd, sans HTML injecté.
	if strings.Contains(body, "<script>alert(1)") || !strings.Contains(body, `<pre class="cmd">&lt;script&gt;alert(1)&lt;/script&gt;`) {
		t.Fatal("commande non échappée")
	}
	// Une mesure ajoutée apparaît au rendu suivant.
	add(store.CommandMeasure{RunID: r3.ID, Command: "make lint", StartedAt: t0, DurationMS: 1000, PeakBytes: ip(1 << 20), CPUMS: ip(10), OOMKills: ii(0)})
	body = main(t, do(h, "GET", "/tickets/1", nil).Body.String())
	if !strings.Contains(body, "make lint") {
		t.Fatal("mesure absente au rendu suivant")
	}
}

// Sans exécution, pas de section.
func TestSheetWithoutRunsHasNoMeasures(t *testing.T) {
	h, s, _, _ := app(t)
	sheet(t, s)
	if body := main(t, do(h, "GET", "/tickets/1", nil).Body.String()); strings.Contains(body, "Mesures des commandes") {
		t.Fatal("section inattendue")
	}
}

// La section est visible quel que soit l'onglet ouvert.
func TestMeasuresShownOnEveryTab(t *testing.T) {
	h, s, _, _ := app(t)
	tk := sheet(t, s)
	s.CreateSubscription("perso", "tok")
	r, _ := s.StartRun(tk.ID, 1, "developpeur", "opus")
	s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: "ls", StartedAt: time.Now(), DurationMS: 1})
	s.PutSection(tk.ID, "spec", "x")
	for _, part := range []string{"", "?partie=spec"} {
		if body := main(t, do(h, "GET", "/tickets/1"+part, nil).Body.String()); !strings.Contains(body, `<pre class="cmd">ls</pre>`) {
			t.Fatalf("onglet %q sans mesures", part)
		}
	}
}
