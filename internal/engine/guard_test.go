package engine_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitIdentity donne une identité aux commits faits par les tests et par Newton.
func gitIdentity(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@t")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@t")
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", args, out)
	}
}

// commitFile écrit un fichier dans dir et le commite.
func commitFile(t *testing.T, dir, name, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-m", "modifie "+name)
}

// seed ajoute un fichier sur la branche principale du dépôt distant du banc.
func (b *bench) seed(t *testing.T, name, content string) {
	t.Helper()
	repo := filepath.Join(b.data, "repos", "boutique")
	commitFile(t, repo, name, content)
	git(t, repo, "push", "origin", "HEAD:main")
}

func TestDeveloperTouchingCIStops(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	version := "v1"
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, ".github/workflows/ci.yml", version+"\n") })
	tk := b.ticket(t, "feature", "CI")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "cifiles" || !strings.Contains(got.Error, ".github/workflows/ci.yml") {
		t.Fatalf("ticket non arrêté : %+v", got)
	}
	if n := len(b.f.callsOf("relecteur")); n != 0 {
		t.Fatal("relecteur lancé malgré les fichiers de CI", n)
	}
	if err := b.e.AllowCIFiles(tk.ID); err != nil {
		t.Fatal(err)
	}
	// Le Relecteur renvoie une fois : le Développeur repasse en rechangeant le fichier.
	b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	version = "v2"
	b.drain()
	if n := len(b.f.callsOf("relecteur")); n != 1 {
		t.Fatal("relecteur non lancé après autorisation", n)
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "cifiles" {
		t.Fatalf("nouvelle modification de la CI non arrêtée : %+v", got)
	}
	b.e.AllowCIFiles(tk.ID)
	// Un passage qui ne rechange pas le fichier n'arrête plus.
	b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "autre.txt", "x\n") })
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State == "cifiles" {
		t.Fatalf("arrêté sans nouvelle modification de la CI : %+v", got)
	}
}

func TestReviewerGetsTouchedTests(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.seed(t, "total_test.go", "package x\n")
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "total_test.go", "package x // changé\n") })
	b.f.set("relecteur", runner_ok("revue sans le chemin"), runner_ok("revue sans le chemin"))
	tk := b.ticket(t, "feature", "Total")
	b.drain()
	c := b.f.callsOf("relecteur")
	if len(c) != 2 || !strings.Contains(c[0].Prompt, "Tests existants modifiés ou supprimés") || !strings.Contains(c[0].Prompt, "total_test.go") {
		t.Fatalf("%d appels du relecteur, liste absente de la consigne", len(c))
	}
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "ne justifie pas") {
		t.Fatalf("revue sans justification acceptée : %+v", got)
	}
	runs, _ := b.s.RunsByTicket(tk.ID)
	if last := runs[len(runs)-1]; last.Status != "failed" || !strings.Contains(last.Error, "total_test.go") {
		t.Fatalf("%+v", last)
	}
	// Relancé, avec une revue qui cite le chemin : acceptée.
	b.f.set("relecteur", runner_ok("total_test.go : le test suit la nouvelle règle de la spec."))
	b.e.Retry(tk.ID)
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.Step == "revue" || got.State == "failed" {
		t.Fatalf("revue justifiée refusée : %+v", got)
	}
}
