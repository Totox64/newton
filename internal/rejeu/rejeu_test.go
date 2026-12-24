package rejeu_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/rejeu"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

func TestReplay(t *testing.T) {
	s, err := storetest.Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p1, _ := s.CreateProject("p1", "u1", "main")
	p2, _ := s.CreateProject("p2", "u2", "main")
	s.CreateSubscription("a", "tok")
	r1, _ := s.StartProjectRun(p1.ID, 1, "eclaireur", "haiku")
	r2, _ := s.StartProjectRun(p2.ID, 1, "eclaireur", "haiku")

	// Part par défaut (50 %) de 8 cœurs et 16 Go : la tranche n est un pic de (n×10 − 5) % de 8 Go.
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	add := func(run int64, cmd string, at int, band int, weight int, origin string, wait time.Duration) {
		t.Helper()
		m := store.CommandMeasure{RunID: run, Command: cmd, StartedAt: t0.Add(time.Duration(at) * time.Second), DurationMS: 10000, Origin: origin}
		if band > 0 {
			peak, cpu := int64(band*10-5)*(8<<30)/100, int64(1)
			m.PeakBytes, m.CPUMS = &peak, &cpu
		}
		if weight >= 0 {
			m.Weight = &weight
		}
		ms := wait.Milliseconds()
		m.WaitMS = &ms
		if err := s.AddCommandMeasure(m); err != nil {
			t.Fatal(err)
		}
	}
	add(r1.ID, "go test ./secret-a", 0, 1, 3, "", 0)
	add(r1.ID, "go test ./secret-b", 100, 1, 3, "estimé", 0)
	add(r1.ID, "go test ./secret-a", 200, 1, 3, "", 0) // l'ancienne règle rejouée la dit apprise
	add(r1.ID, "go vet", 300, 5, 5, "", 0)
	add(r1.ID, "make lint ./secret-x", 400, 3, -1, "", 0)
	add(r1.ID, "make lint ./secret-y", 405, 3, -1, "", 0) // chevauche la précédente : n'en sait rien
	add(r1.ID, "make lint ./secret-z", 500, 5, -1, "", 0)
	add(r1.ID, "ls secret", 600, 1, 0, "", 0)           // non pesée
	add(r1.ID, "go test ./secret-c", 700, 0, 3, "", 0)  // charge inconnue
	add(r1.ID, "go test ./secret-d", 750, 5, -1, "", 0) // lourde, finie après le passage au hook de la suivante
	add(r2.ID, "go test ./secret-a", 800, 5, -1, "", 0) // autre projet
	// Présentée au hook à t=50 puis restée en file : seule la première mesure est alors finie. Comptée depuis son
	// démarrage à t=900, elle hériterait de la mesure lourde et serait surestimée.
	add(r1.ID, "go test ./secret-k", 900, 1, -1, "", 850*time.Second)

	// Third project: measures on which the two rules differ.
	p3, _ := s.CreateProject("p3", "u3", "main")
	r3, _ := s.StartProjectRun(p3.ID, 1, "eclaireur", "haiku")
	// Under 1 s on 3 of the 4 cores of the share, with little RAM: band 1, but band 5 for the previous rule.
	short := func(cmd string, at int) {
		t.Helper()
		peak, cpu := int64(101<<20), int64(900) // just above the light threshold: the real weight stays the band
		if err := s.AddCommandMeasure(store.CommandMeasure{RunID: r3.ID, Command: cmd, StartedAt: t0.Add(time.Duration(at) * time.Second),
			DurationMS: 300, PeakBytes: &peak, CPUMS: &cpu}); err != nil {
			t.Fatal(err)
		}
	}
	short("python3 secret-a.py", 1000)
	short("python3 secret-b.py", 1100) // previous rule: estimated 5 from the first one
	add(r3.ID, "go test ./...", 1200, 5, -1, "", 0)
	add(r3.ID, "go test ./secret-one", 1300, 1, -1, "", 0) // previous rule: estimated from "./..."
	add(r3.ID, "go test ./secret-two", 1400, 1, -1, "", 0)

	got, err := rejeu.Run(s, "/data", 8, 16<<30)
	if err != nil {
		t.Fatal(err)
	}
	want := rejeu.Result{CPU: 50, Mem: 50, NCPU: 8, MemTotal: 16 << 30, Commands: 15,
		Old:    rejeu.Counts{Learned: 1, Estimated: 7, Start: 7, Under: 5, UnderHeavy: 5, Over: 5, ShortHigh: 2},
		New:    rejeu.Counts{Learned: 1, Estimated: 6, Start: 8, Under: 5, UnderHeavy: 5, Over: 3, ShortHigh: 1},
		Threes: rejeu.Threes{Total: 4, Start: 2, Learned: 1, Estimated: 1}}
	if got != want {
		t.Errorf("%+v\nattendu %+v", got, want)
	}
	text := got.Text()
	for _, s := range []string{"CPU 50 % de 8 cœurs", "RAM 50 % de 16 Go", "commandes pesées à charge connue : 15", "même charge réelle (RAM seule sous 1 s)", "moins de 1 s à 3 ou plus", "poids 3 enregistrés : 4 (départ 2, appris 1, estimé 1)"} {
		if !strings.Contains(text, s) {
			t.Errorf("il manque %q :\n%s", s, text)
		}
	}
	if strings.Contains(text, "secret") || strings.Contains(text, "make") || strings.Contains(text, "go ") {
		t.Errorf("texte de commande dans la sortie :\n%s", text)
	}
}

// A light command is learned at 0 the second time: right with the new rule, over-estimated with the old one.
func TestReplayZeroWeight(t *testing.T) {
	s, err := storetest.Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, _ := s.CreateProject("p", "u", "main")
	s.CreateSubscription("a", "tok")
	r, _ := s.StartProjectRun(p.ID, 1, "eclaireur", "haiku")
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	for i := range 2 {
		peak, cpu := int64(10<<20), int64(1)
		if err := s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: "go test ./a", StartedAt: t0.Add(time.Duration(i) * time.Minute),
			DurationMS: 100, PeakBytes: &peak, CPUMS: &cpu}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := rejeu.Run(s, "/data", 8, 16<<30)
	if err != nil {
		t.Fatal(err)
	}
	if want := (rejeu.Counts{Learned: 1, Start: 1, Over: 2, ShortHigh: 1}); got.Old != want {
		t.Errorf("ancienne %+v", got.Old)
	}
	if want := (rejeu.Counts{Learned: 1, Start: 1, Over: 1, ShortHigh: 1}); got.New != want {
		t.Errorf("nouvelle %+v", got.New)
	}
}
