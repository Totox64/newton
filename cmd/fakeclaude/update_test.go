package main_test

import (
	"os"
	"strings"
	"testing"
)

// La mise à jour du CLI par Newton n'est pas un appel d'agent : réponse immédiate, rien d'enregistré.
func TestVersionAndUpdate(t *testing.T) {
	bin, scenario := build(t), t.TempDir()
	t.Setenv("FAKECLAUDE_SLEEP_MS", "60000")
	if c := play(t, bin, scenario, t.TempDir(), "--version"); c.code != 0 || !strings.HasPrefix(c.out, "0.0.0 (faux CLI)") {
		t.Fatalf("%+v", c)
	}
	if c := play(t, bin, scenario, t.TempDir(), "update"); c.code != 0 {
		t.Fatalf("%+v", c)
	}
	if entries, _ := os.ReadDir(scenario); len(entries) != 0 {
		t.Fatal("appel enregistré :", entries[0].Name())
	}
}
