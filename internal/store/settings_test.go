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
	a, err := store.Open(path)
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
	b, err := store.Open(path)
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
	a, err := store.Open(path)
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
	b, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if n, err := b.MaxAgents(); err != nil || n != 8 {
		t.Fatal(n, err)
	}
}
