package engine_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"newton/internal/engine"
)

// put writes a small file, with its folders.
func put(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func wantKept(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); err != nil {
			t.Error("disparu :", p, err)
		}
	}
}

func wantGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Error("toujours là :", p, err)
		}
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestCleanClosedPiecesKeepsWhatTheSheetReads(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir, outside := filepath.Join(root, "7"), filepath.Join(root, "dehors")
	kept := []string{
		put(t, filepath.Join(dir, "capture.png")),
		put(t, filepath.Join(dir, "journal.log")),
		put(t, filepath.Join(dir, "utilisateur", "jointe.png")),
		put(t, filepath.Join(dir, "auditeur", "capture.png")),
		put(t, filepath.Join(outside, "f")),
	}
	put(t, filepath.Join(dir, "newton", "fiche.md"))
	put(t, filepath.Join(dir, "profil-chrome", "Default", "Cookies"))
	put(t, filepath.Join(dir, "depot", "bin", "newton"))
	symlink(t, outside, filepath.Join(dir, "depot", "vers-dehors"))
	symlink(t, outside, filepath.Join(dir, "lien-dossier"))
	symlink(t, filepath.Join(dir, "depot"), filepath.Join(dir, "lien-interne"))
	symlink(t, filepath.Join(outside, "f"), filepath.Join(dir, "lien-fichier"))

	for range 2 { // the second time, there is nothing left to do
		if err := engine.CleanClosedPiecesForTest(dir); err != nil {
			t.Fatal(err)
		}
	}
	wantKept(t, kept...)
	wantKept(t, filepath.Join(dir, "lien-fichier"))
	wantGone(t, filepath.Join(dir, "newton"), filepath.Join(dir, "profil-chrome"), filepath.Join(dir, "depot"),
		filepath.Join(dir, "lien-dossier"), filepath.Join(dir, "lien-interne"))
}

func TestCleanClosedPiecesOfAMissingOrLinkedFolder(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := engine.CleanClosedPiecesForTest(filepath.Join(root, "absent")); err != nil {
		t.Fatal(err)
	}
	kept := put(t, filepath.Join(root, "dehors", "sous", "f"))
	link := filepath.Join(root, "7")
	symlink(t, filepath.Join(root, "dehors"), link)
	if err := engine.CleanClosedPiecesForTest(link); err == nil {
		t.Fatal("un lien à la place du dossier doit être refusé")
	}
	wantKept(t, kept, link)
}

func TestCleanClosedPiecesGoesOnAfterAFailure(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root supprime tout")
	}
	dir := filepath.Join(t.TempDir(), "7")
	put(t, filepath.Join(dir, "a", "f"))
	put(t, filepath.Join(dir, "b", "f"))
	// A folder of a read-only directory cannot be removed from it, and RemoveTree does not change its parent.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	err := engine.CleanClosedPiecesForTest(dir)
	if err == nil {
		t.Fatal("aucune erreur")
	}
	// Both were emptied: the first failure did not stop the second removal.
	wantGone(t, filepath.Join(dir, "a", "f"), filepath.Join(dir, "b", "f"))
}
