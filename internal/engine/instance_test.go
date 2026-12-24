package engine_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"newton/internal/engine"
)

// Revue finale : deux instances (réelle et de test) ont toutes deux une exécution n° 1 ; leurs marqueurs ne doivent
// jamais coïncider, sinon la fin de l'une arrête les agents de l'autre.
func TestRunMarkUniquePerInstance(t *testing.T) {
	t.Parallel()
	var marks []string
	for i := 0; i < 2; i++ {
		b := newBench(t)
		b.happy()
		b.ticket(t, "feature", "Filtre")
		b.drain()
		m := b.f.callsOf("analyste")[0].Mark
		if !strings.HasSuffix(m, "-1") || len(m) < 10 {
			t.Fatalf("marqueur %q", m)
		}
		marks = append(marks, m)
	}
	if marks[0] == marks[1] {
		t.Fatal("même marqueur pour deux instances :", marks[0])
	}
}

// Revue finale : chaque instance a son propre dossier de sockets, supprimé à l'arrêt.
func TestRunDirPerInstance(t *testing.T) {
	// Not parallel: the test changes the environment of the process.
	base := shortTemp(t)
	t.Setenv("XDG_RUNTIME_DIR", base)
	a := engine.New(engine.Deps{DataDir: t.TempDir()})
	b := engine.New(engine.Deps{DataDir: t.TempDir()})
	if a.RunDirForTest() == b.RunDirForTest() || !strings.HasPrefix(a.RunDirForTest(), base+"/newton/") {
		t.Fatal(a.RunDirForTest(), b.RunDirForTest())
	}
	os.MkdirAll(a.RunDirForTest(), 0o700)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.Run(ctx)
	if _, err := os.Stat(a.RunDirForTest()); err == nil {
		t.Fatal("dossier de sockets resté après l'arrêt")
	}
}

func shortTemp(t *testing.T) string {
	dir, err := os.MkdirTemp("", "nr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}
