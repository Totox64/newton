package navigateur_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"newton/internal/navigateur"
)

// Un navigateur encore en vie, qui écrit dans son profil, est arrêté avant la suppression du dossier : sinon il le
// recréerait. Son groupe de processus compte aussi un enfant qui ne cite pas le profil.
func TestRemoveStopsTheBrowserFirst(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audit")
	profile := filepath.Join(dir, "navigateur", "p1", "profil")
	other := filepath.Join(t.TempDir(), "ecrit-par-l-enfant")
	script := `(while :; do echo >> "$1"; sleep 0.01; done) & while :; do mkdir -p "${0#*=}"; echo > "${0#*=}/etat"; sleep 0.01; done`
	cmd := exec.Command("sh", "-c", script, "--user-data-dir="+profile, other)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // comme Chrome : hors du groupe de l'agent
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	t.Cleanup(func() { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); <-done })
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		_, a := os.Stat(filepath.Join(profile, "etat"))
		_, b := os.Stat(other)
		if a == nil && b == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("le faux navigateur n'écrit pas")
		}
	}

	if err := navigateur.Remove(dir); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(other)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("dossier recréé :", err)
	}
	if after, _ := os.Stat(other); after.Size() != before.Size() {
		t.Fatal("l'enfant du navigateur tourne encore")
	}
}

// Le raccourci qu'une commande tuée net a laissé dans /tmp disparaît avec le dossier qu'il désigne.
func TestRemoveSweepsTheShortcut(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "audit")
	profile := filepath.Join(dir, "navigateur", "p1")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	short, err := os.MkdirTemp("/tmp", "newton-nav-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	if err := os.Symlink(profile, filepath.Join(short, "t")); err != nil {
		t.Fatal(err)
	}
	if err := navigateur.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(short); !os.IsNotExist(err) {
		t.Fatal("raccourci restant :", err)
	}
}
