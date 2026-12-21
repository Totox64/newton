package web_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// actionsSection rend la section « Actions connues » d'une page projet.
func actionsSection(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `id="actions-connues"`)
	if i < 0 {
		t.Fatal("section absente")
	}
	j := strings.Index(body[i:], "</section>")
	return body[i : i+j]
}

func TestActionsSection(t *testing.T) {
	h, s, fe, _ := app(t)
	fe.qs = capped() // 8 cœurs, 16 Go ; part 50 % : 4 cœurs, 8 Go
	pa, _ := s.CreateProject("a", "u", "main")
	pb, _ := s.CreateProject("b", "u", "main")
	pc, _ := s.CreateProject("c", "u", "main")
	s.CreateSubscription("perso", "tok")
	ta, _ := s.CreateTicket(pa.ID, "bug", "t", "d")
	tb, _ := s.CreateTicket(pb.ID, "bug", "t", "d")
	tc, _ := s.CreateTicket(pc.ID, "bug", "t", "d")
	ra, _ := s.StartRun(ta.ID, 1, "developpeur", "opus")
	rb, _ := s.StartRun(tb.ID, 1, "developpeur", "opus")
	rc, _ := s.StartRun(tc.ID, 1, "developpeur", "opus")
	t0 := time.Now().Add(-time.Hour)
	n := 0
	add := func(run int64, cmd string, peak *int64) {
		n++
		m := store.CommandMeasure{RunID: run, Command: cmd, StartedAt: t0.Add(time.Duration(n) * time.Second), DurationMS: 1000}
		if peak != nil {
			m.PeakBytes, m.CPUMS = peak, ip(0)
		}
		if err := s.AddCommandMeasure(m); err != nil {
			t.Fatal(err)
		}
	}
	add(ra.ID, "go test ./...", ip(5<<30)) // 5 Go sur 8 : trop lourde
	add(ra.ID, "cd /x && go test ./...", ip(5<<30))
	add(ra.ID, "docker compose up -d", nil) // seulement inconnue
	add(ra.ID, "git status", ip(1<<20))
	add(rb.ID, "go test ./...", ip(1<<30)) // même commande dans B : ses propres chiffres
	add(rc.ID, "ls -la", ip(1<<20))

	a := actionsSection(t, do(h, "GET", "/projets/1", nil).Body.String())
	for _, want := range []string{"<code>go test ./...</code>", `w w5">5<`, "2 / 10", "trop lourde", "<code>docker compose up -d</code>", "3 ?", "0 / 10", "pas encore appris"} {
		if !strings.Contains(a, want) {
			t.Errorf("A : manque %q dans %s", want, a)
		}
	}
	if strings.Contains(a, "<td><code>git status") || strings.Contains(a, "Aucune action connue") {
		t.Errorf("A : %s", a)
	}
	b := actionsSection(t, do(h, "GET", "/projets/2", nil).Body.String())
	if !strings.Contains(b, `w w2">2<`) || !strings.Contains(b, "1 / 10") || strings.Contains(b, "trop lourde") {
		t.Errorf("B : %s", b)
	}
	// Projet avec seulement une commande non pesée, et projet sans mesure : message, pas de tableau.
	s.CreateProject("d", "u", "main")
	for _, id := range []string{"3", "4"} {
		c := actionsSection(t, do(h, "GET", "/projets/"+id, nil).Body.String())
		if !strings.Contains(c, "Aucune action connue") || strings.Contains(c, "<table") {
			t.Errorf("projet %s : %s", id, c)
		}
	}

	// Critère 6 : la commande non pesée reste sur la fiche du ticket.
	if fiche := do(h, "GET", "/tickets/1", nil).Body.String(); !strings.Contains(fiche, "git status") || !strings.Contains(fiche, "Mesures des commandes") {
		t.Error("fiche : mesure non pesée disparue")
	}

	// Critère 18 : une part de RAM plus petite fait monter le poids, sans nouvelle mesure.
	// Le faux moteur n'enregistre pas la part : on l'enregistre comme le fait le vrai.
	if rec := do(h, "POST", "/reglages/part-machine", url.Values{"cpu": {"50"}, "ram": {"20"}}); rec.Code >= 400 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	s.SetMachineShare(50, 20) // 1 Go sur 3,2 Go = 31 % : tranche 4
	after := actionsSection(t, do(h, "GET", "/projets/2", nil).Body.String())
	if !strings.Contains(after, `w w4">4<`) || !strings.Contains(after, "1 / 10") {
		t.Errorf("après : %s", after)
	}
}
