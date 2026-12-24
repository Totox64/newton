package store_test

import (
	"path/filepath"
	"testing"

	"newton/internal/store"
)

// Sans réglage enregistré, la part de machine vaut 50 % / 50 %.
func TestMachineShareDefault(t *testing.T) {
	s := open(t)
	cpu, mem, err := s.MachineShare()
	if err != nil || cpu != 50 || mem != 50 {
		t.Fatal(cpu, mem, err)
	}
}

// Le réglage survit à la fermeture de la base, et se remplace.
func TestMachineSharePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	a, err := store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetMachineShare(30, 70); err != nil {
		t.Fatal(err)
	}
	if err := a.SetMachineShare(20, 60); err != nil {
		t.Fatal(err)
	}
	a.Close()
	b, err := store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	cpu, mem, err := b.MachineShare()
	if err != nil || cpu != 20 || mem != 60 {
		t.Fatal(cpu, mem, err)
	}
}

// Le nombre d'arrêts forcés s'enregistre avec la fin de l'exécution et se relit ; il vaut 0 par défaut.
func TestRunOOMKills(t *testing.T) {
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, err := s.CreateTicket(p.ID, "feature", "t", "")
	if err != nil {
		t.Fatal(err)
	}
	sub, _ := s.CreateSubscription("a", "tok")
	r, err := s.StartRun(tk.ID, sub.ID, "dev", "m")
	if err != nil || r.OOMKills != 0 {
		t.Fatal(r, err)
	}
	if err := s.FinishRun(r.ID, "failed", store.RunOutcome{OOMKills: 2}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Run(r.ID)
	if err != nil || got.OOMKills != 2 {
		t.Fatal(got, err)
	}
}

// Sans réglage enregistré, la limite d'agents vaut 5.
func TestMaxAgentsDefault(t *testing.T) {
	s := open(t)
	n, err := s.MaxAgents()
	if err != nil || n != 5 {
		t.Fatal(n, err)
	}
}

// La limite d'agents survit à la fermeture de la base, et se remplace.
func TestMaxAgentsPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	a, err := store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetMaxAgents(12); err != nil {
		t.Fatal(err)
	}
	if err := a.SetMaxAgents(8); err != nil {
		t.Fatal(err)
	}
	a.Close()
	b, err := store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if n, err := b.MaxAgents(); err != nil || n != 8 {
		t.Fatal(n, err)
	}
}

// Sans consultation, le projet de la barre est le seul projet existant ; avec zéro ou plusieurs, aucun.
func TestLastProjectWithoutConsultation(t *testing.T) {
	s := open(t)
	if p, ok, err := s.LastProject(); err != nil || ok {
		t.Fatal(p, ok, err)
	}
	a, _ := s.CreateProject("a", "u", "main")
	if p, ok, err := s.LastProject(); err != nil || !ok || p.ID != a.ID || p.Name != "a" {
		t.Fatal(p, ok, err)
	}
	s.CreateProject("b", "u", "main")
	if p, ok, err := s.LastProject(); err != nil || ok {
		t.Fatal(p, ok, err)
	}
}

// Le dernier projet noté est rendu, et il survit à la fermeture de la base.
func TestLastProjectPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	s, err := store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.CreateProject("a", "u", "main")
	b, _ := s.CreateProject("b", "u", "main")
	for _, id := range []int64{a.ID, b.ID, a.ID} {
		if err := s.SetLastProject(id); err != nil {
			t.Fatal(err)
		}
		if p, ok, err := s.LastProject(); err != nil || !ok || p.ID != id {
			t.Fatal(id, p, ok, err)
		}
	}
	s.Close()
	s, err = store.OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if p, ok, err := s.LastProject(); err != nil || !ok || p.ID != a.ID {
		t.Fatal(p, ok, err)
	}
}

// Renoter le même projet, ou un projet inexistant, n'écrit rien : les pages ouvertes ne se rafraîchissent pas.
func TestSetLastProjectWritesOnlyOnChange(t *testing.T) {
	s := open(t)
	a, _ := s.CreateProject("a", "u", "main")
	s.CreateProject("b", "u", "main")
	if err := s.SetLastProject(a.ID); err != nil {
		t.Fatal(err)
	}
	before, err := s.Changes()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{a.ID, 999, 0} {
		if err := s.SetLastProject(id); err != nil {
			t.Fatal(id, err)
		}
	}
	after, _ := s.Changes()
	if p, ok, err := s.LastProject(); err != nil || !ok || p.ID != a.ID || after != before {
		t.Fatal(p, ok, err, before, after)
	}
}
