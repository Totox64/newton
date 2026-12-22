package update_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"newton/internal/update"
)

func exe(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "newton")
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInstallAndSwitchLink(t *testing.T) {
	d := update.Dir(t.TempDir())
	if d.Current() != "" {
		t.Fatal("aucune version installée")
	}
	for _, c := range []string{"aaa", "bbb"} {
		if err := d.Add(c, exe(t, c)); err != nil {
			t.Fatal(err)
		}
	}
	if d.Current() != "" {
		t.Fatal("ajouter une version ne la met pas en service")
	}
	for _, c := range []string{"aaa", "bbb"} {
		if err := d.Switch(c); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(d.Link())
		if err != nil || string(b) != c || d.Current() != c {
			t.Fatal(string(b), d.Current(), err)
		}
	}
	// Lien relatif : le dossier de données peut être déplacé.
	if target, _ := os.Readlink(d.Link()); filepath.IsAbs(target) {
		t.Fatal(target)
	}
	if fi, err := os.Stat(d.Exe("aaa")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatal(fi.Mode(), err)
	}
	if fi, _ := os.Stat(string(d)); fi.Mode().Perm() != 0o700 {
		t.Fatal(fi.Mode())
	}
	if err := d.Switch("absente"); err == nil || d.Current() != "bbb" {
		t.Fatal("le lien ne doit pas pointer sur une version absente", err)
	}
}

func TestState(t *testing.T) {
	d := update.Dir(t.TempDir())
	if s, err := d.State(); err != nil || s.Pending != nil || s.Result != nil {
		t.Fatal(s, err)
	}
	want := update.State{Pending: &update.Pending{Attempt: "a1", Commit: "bbb", From: "aaa"}, Previous: "000"}
	if err := d.SaveState(want); err != nil {
		t.Fatal(err)
	}
	got, err := d.State()
	if err != nil || got.Pending == nil || *got.Pending != *want.Pending || got.Previous != "000" {
		t.Fatalf("%+v %v", got, err)
	}
	if fi, err := os.Stat(filepath.Join(string(d), "etat.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode(), err)
	}
	if tmp, _ := filepath.Glob(filepath.Join(string(d), "*.tmp")); len(tmp) != 0 {
		t.Fatal("fichier temporaire resté", tmp)
	}
}

// Le ménage garde les plus récents, et toujours la version en service et la précédente, même très anciennes.
func TestPrune(t *testing.T) {
	d := update.Dir(t.TempDir())
	old := time.Now().Add(-100 * time.Hour)
	names := []string{"v0", "v1", "v2", "v3", "v4", "v5", "v6", "v7"}
	os.MkdirAll(d.Backups(), 0o700)
	for i, v := range names {
		if err := d.Add(v, exe(t, v)); err != nil {
			t.Fatal(err)
		}
		at := old.Add(time.Duration(i) * time.Hour)
		os.Chtimes(filepath.Dir(d.Exe(v)), at, at)
		b := filepath.Join(d.Backups(), v+".db")
		os.WriteFile(b, nil, 0o600)
		os.Chtimes(b, at, at)
	}
	d.Switch("v0")
	if err := d.Prune("v1"); err != nil {
		t.Fatal(err)
	}
	list := func(dir string) (out string) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			out += e.Name() + " "
		}
		return out
	}
	if got := list(filepath.Join(string(d), "versions")); got != "v0 v1 v5 v6 v7 " {
		t.Fatal(got)
	}
	if got := list(d.Backups()); got != "v3.db v4.db v5.db v6.db v7.db " {
		t.Fatal(got)
	}
	if update.KeptVersions != 5 || update.KeptBackups != 5 {
		t.Fatal(update.KeptVersions, update.KeptBackups)
	}
}
