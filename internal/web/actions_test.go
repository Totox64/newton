package web_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"newton/internal/actweight"
	"newton/internal/engine"
	"newton/internal/store"
)

func TestActionsSection(t *testing.T) {
	h, s, fe, data := app(t)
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

	acts := func(p store.Project) map[string]actweight.Action {
		l, err := engine.ProjectActions(s, data, capped(), p)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]actweight.Action{}
		for _, a := range l {
			m[a.Command] = a
		}
		return m
	}

	// Le calcul des actions du projet A reste correct.
	a := acts(pa)
	if g := a["go test ./..."]; g.Weight != 5 || g.Samples != 2 || !g.Heavy {
		t.Errorf("A go test : %+v", g)
	}
	if d := a["docker compose up -d"]; d.Weight != 3 || d.Learned() || d.Samples != 0 {
		t.Errorf("A docker : %+v", d)
	}
	if _, ok := a["git status"]; ok {
		t.Error("A : git status ne doit pas être une action pesée")
	}

	// Critères 1 et 2 : plus de section « Actions connues » sur la page projet.
	s.CreateProject("d", "u", "main")
	for _, id := range []string{"1", "3", "4"} {
		rec := do(h, "GET", "/projets/"+id, nil)
		if rec.Code != 200 {
			t.Fatal(id, rec.Code)
		}
		for _, no := range []string{`id="actions-connues"`, "Actions connues", "Aucune action connue", "actions-table"} {
			if strings.Contains(rec.Body.String(), no) {
				t.Errorf("projet %s : %q ne doit plus apparaître", id, no)
			}
		}
	}

	// Critère 4 : la commande non pesée reste sur la fiche du ticket.
	if fiche := do(h, "GET", "/tickets/1", nil).Body.String(); !strings.Contains(fiche, "git status") || !strings.Contains(fiche, "Mesures des commandes") {
		t.Error("fiche : mesure non pesée disparue")
	}

	// Critère 18 : une part de RAM plus petite fait monter le poids, sans nouvelle mesure.
	if g := acts(pb)["go test ./..."]; g.Weight != 2 || g.Samples != 1 || !g.Learned() {
		t.Errorf("B avant : %+v", g)
	}
	// Le faux moteur n'enregistre pas la part : on l'enregistre comme le fait le vrai.
	if rec := do(h, "POST", "/reglages/part-machine", url.Values{"cpu": {"50"}, "ram": {"20"}}); rec.Code >= 400 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	s.SetMachineShare(50, 20) // 1 Go sur 3,2 Go = 31 % : tranche 4
	if g := acts(pb)["go test ./..."]; g.Weight != 4 || g.Samples != 1 {
		t.Errorf("B après : %+v", g)
	}
}
