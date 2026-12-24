package engine_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"newton/internal/engine"
	"newton/internal/runner"
)

// La durée enregistrée en base est celle mesurée par Newton, pour un ticket comme pour un projet, avec ou sans
// résultat : le vrai lanceur, sans plafond, joue un faux CLI qui attend 300 ms et annonce 10 ms.
func TestRecordedDurationIsMeasured(t *testing.T) {
	// Not parallel: the test changes the environment of the process.
	bin := filepath.Join(t.TempDir(), "fakeclaude")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/fakeclaude").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	result := func(output string) string {
		return `{"type":"result","is_error":false,"result":"ok","session_id":"s","duration_ms":10,"structured_output":` + output + `}` + "\n"
	}
	for _, c := range []struct {
		name, agent, script, status string
		project                     bool
	}{
		{"ticket", "analyste", result(`{"status":"done","section":"## Besoin"}`), "done", false},
		{"ticket sans résultat", "analyste", "", "failed", false},
		{"projet", "eclaireur", result(`{"status":"done","section":"## Démarrer"}`), "done", true},
		{"projet sans résultat", "eclaireur", "", "failed", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBench(t)
			scen := t.TempDir()
			os.WriteFile(filepath.Join(scen, c.agent+".jsonl"), []byte(c.script), 0o644)
			t.Setenv("FAKECLAUDE_SCRIPT_DIR", scen)
			t.Setenv("FAKECLAUDE_SLEEP_MS", "300")
			d := b.deps()
			d.Run, d.ClaudeBin = runner.Run, bin
			b.e = engine.New(d)
			if c.project {
				b.sheetless()
			} else {
				b.ticket(t, "feature", "Filtre")
			}
			// Un seul passage : seule la première exécution est lue.
			b.e.Tick(context.Background())
			b.e.Wait()
			r, err := b.s.Run(1)
			if err != nil || r.Agent != c.agent || r.Status != c.status || r.DurationMS < 300 {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}
