package engine_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"newton/internal/engine"
)

func TestListUserPieces(t *testing.T) {
	t.Parallel()
	if got := engine.ListUserPieces(filepath.Join(t.TempDir(), "absent")); len(got) != 0 {
		t.Fatalf("dossier absent : %v", got)
	}
	d := t.TempDir()
	for _, n := range []string{"b.png", "a.txt", ".cache"} {
		os.WriteFile(filepath.Join(d, n), []byte("x"), 0o644)
	}
	os.Mkdir(filepath.Join(d, "sous"), 0o755)
	os.Symlink("/etc/passwd", filepath.Join(d, "lien.txt"))
	if got := engine.ListUserPieces(d); !slices.Equal(got, []string{"a.txt", "b.png"}) {
		t.Fatalf("%v", got)
	}
}
