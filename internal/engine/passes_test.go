package engine_test

import (
	"strings"
	"testing"
)

func TestSecondDeveloperPassReceivesTheFirst(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.f.set("developpeur", runner_ok("DEV-UN"), runner_ok("DEV-DEUX"))
	b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	b.ticket(t, "feature", "Filtre")
	b.s.SetProjectAutonomous(1, true)
	b.ff.set(open("pending"))
	b.drain()
	calls := b.f.callsOf("developpeur")
	if len(calls) < 2 {
		t.Fatal("exécutions du Développeur :", len(calls))
	}
	if strings.Contains(calls[0].Prompt, "Ce sera la passe") {
		t.Fatal(calls[0].Prompt)
	}
	for _, s := range []string{"DEV-UN", "Ce sera la passe 2 de ta partie"} {
		if !strings.Contains(calls[1].Prompt, s) {
			t.Errorf("%q absent :\n%s", s, calls[1].Prompt)
		}
	}
}

func TestRedoneArchitectureReceivesItsOldPass(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.f.set("architecte", runner_ok("ARCHI-UN"), runner_ok("ARCHI-DEUX"))
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	if err := b.e.RequestChange(tk.ID, "spec", "plus court"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	calls := b.f.callsOf("architecte")
	if len(calls) != 2 {
		t.Fatal("exécutions de l'Architecte :", len(calls))
	}
	for _, s := range []string{"ARCHI-UN", "à refaire : ces passes ne sont plus à jour", "Ce sera la passe 2 de ta partie"} {
		if !strings.Contains(calls[1].Prompt, s) {
			t.Errorf("%q absent :\n%s", s, calls[1].Prompt)
		}
	}
}
