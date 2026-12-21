package engine_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/quota"
	"newton/internal/runner"
	"newton/internal/store"
)

// Ces tests utilisent le vrai systemd utilisateur et les vrais cgroups, avec le faux CLI : ils se sautent
// d'eux-mêmes, avec la raison, sur une machine qui ne permet pas le plafond (CI comprise).

// realBench rend un banc dont les exécutions passent par le vrai lanceur et le vrai plafond, limité à 200 Mo.
// Le dossier de scénario du faux CLI donne à l'Analyste un résultat valide ; script, s'il n'est pas vide, est
// lancé par le faux CLI avant son résultat (dans le même groupe).
func realBench(t *testing.T, script string) *bench {
	t.Helper()
	b := newBench(t)
	m := quota.Detect(b.data)
	if st := m.Status(); !st.Applied {
		t.Skipf("plafond impossible sur cette machine : %s", st.Reason)
	}
	t.Cleanup(m.Stop)
	bin := filepath.Join(t.TempDir(), "fakeclaude")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/fakeclaude").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	scen := t.TempDir()
	ok, err := os.ReadFile("../testmode/scenario/analyste.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(scen, "analyste.jsonl"), ok, 0o644)
	if script != "" {
		os.WriteFile(filepath.Join(scen, "analyste.sh"), []byte(script), 0o644)
	}
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", scen)
	b.quota = m
	d := b.deps()
	d.Run, d.ClaudeBin = runner.Run, bin
	b.e = engine.New(d)
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(50, 50); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("systemctl", "--user", "set-property", "--runtime", m.Slice(), "MemoryMax=200M", "MemorySwapMax=0").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	return b
}

// firstRun lance un seul passage du moteur et rend la première exécution, relue après réouverture de la base.
func firstRun(t *testing.T, b *bench) store.Run {
	t.Helper()
	b.ticket(t, "feature", "Filtre")
	b.e.Tick(context.Background())
	b.e.Wait()
	b.s.Close()
	s, err := store.Open(filepath.Join(b.data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runs, err := s.RunsByTicket(1)
	if err != nil || len(runs) == 0 {
		t.Fatal(runs, err)
	}
	return runs[0]
}

// Critère 16 : une commande de l'agent tuée par le plafond mémoire est comptée sur l'exécution, qui se termine
// normalement ; le compteur est relu après la réouverture de la base.
func TestRealCapCommandKilledIsCounted(t *testing.T) {
	b := realBench(t, "head -c 600m /dev/zero | tail -n 1 > /dev/null\n")
	r := firstRun(t, b)
	if r.Agent != "analyste" || r.Status != "done" || r.OOMKills < 1 {
		t.Fatalf("%+v", r)
	}
}

// Critère 17 : le CLI lui-même tué par le plafond mémoire : l'exécution échoue en nommant le plafond.
func TestRealCapCLIKilledFailsWithMemoryMessage(t *testing.T) {
	b := realBench(t, "")
	t.Setenv("FAKECLAUDE_ALLOC_MB", "600")
	r := firstRun(t, b)
	if r.Status != "failed" || r.OOMKills < 1 || !strings.Contains(r.Error, "CLI tué : plafond mémoire atteint (RAM 50 % = ") {
		t.Fatalf("%+v", r)
	}
}

// Critère 19 : une exécution sans arrêt forcé n'en montre aucun.
func TestRealCapNoKillNoCount(t *testing.T) {
	b := realBench(t, "")
	r := firstRun(t, b)
	if r.Status != "done" || r.OOMKills != 0 {
		t.Fatalf("%+v", r)
	}
}
