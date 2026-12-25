package gitops_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/gitops"
)

// remote crée un dépôt nu avec un commit sur main et renvoie son chemin.
func remote(t *testing.T) string {
	t.Helper()
	src, bare := t.TempDir(), filepath.Join(t.TempDir(), "remote.git")
	run := func(dir string, args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	run(src, "init", "-b", "main")
	os.WriteFile(filepath.Join(src, "README.md"), []byte("x"), 0o644)
	run(src, "add", ".")
	run(src, "commit", "-m", "init")
	run(src, "clone", "--bare", src, bare)
	return bare
}

func TestCloneReturnsDefaultBranch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	b, err := gitops.Clone(context.Background(), remote(t), dir)
	if err != nil || b != "main" {
		t.Fatal(b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatal(err)
	}
}

func TestCloneFailureLeavesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	_, err := gitops.Clone(context.Background(), "/nexiste/pas.git", dir)
	if err == nil {
		t.Fatal("erreur attendue")
	}
	if !strings.Contains(err.Error(), "nexiste") {
		t.Fatalf("l'erreur ne cite pas la sortie de git : %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("dossier laissé derrière")
	}
}

func TestWorktreeLifecycle(t *testing.T) {
	ctx, repo, wt := context.Background(), filepath.Join(t.TempDir(), "repo"), filepath.Join(t.TempDir(), "wt", "12")
	gitops.Clone(ctx, remote(t), repo)
	if err := gitops.Fetch(ctx, repo); err != nil {
		t.Fatal(err)
	}
	if err := gitops.AddWorktree(ctx, repo, wt, "newton/12-filtre", "main"); err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command("git", "-C", wt, "branch", "--show-current").Output()
	if strings.TrimSpace(string(out)) != "newton/12-filtre" {
		t.Fatalf("%s", out)
	}
	if err := gitops.AddWorktree(ctx, repo, wt, "newton/12-filtre", "main"); err != nil {
		t.Fatal("second appel :", err)
	}
	if err := gitops.RemoveWorktree(ctx, repo, wt, "newton/12-filtre"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatal("worktree encore là")
	}
	if out, _ := exec.Command("git", "-C", repo, "branch", "--list", "newton/12-filtre").Output(); strings.TrimSpace(string(out)) != "" {
		t.Fatalf("branche encore là : %s", out)
	}
}

func TestBranchName(t *testing.T) {
	cases := map[string]string{
		"Filtre par date": "newton/12-filtre-par-date", "Été 2027 : ça marche": "newton/12-ete-2027-ca-marche",
		"!!!": "newton/12", "": "newton/12", "  Espaces  ": "newton/12-espaces",
		strings.Repeat("a", 80):        "newton/12-" + strings.Repeat("a", 40),
		strings.Repeat("a", 39) + " b": "newton/12-" + strings.Repeat("a", 39),
	}
	for in, want := range cases {
		if got := gitops.BranchName(12, in); got != want {
			t.Errorf("%q: %s", in, got)
		}
	}
}

// Un réseau bloqué ne doit pas laisser un ticket « en cours » indéfiniment.
func TestGitTimeout(t *testing.T) {
	old := gitops.Timeout
	gitops.Timeout = 300 * time.Millisecond
	defer func() { gitops.Timeout = old }()
	t.Setenv("GIT_SSH_COMMAND", "sleep 30 #")
	dir := filepath.Join(t.TempDir(), "repo")
	start := time.Now()
	_, err := gitops.Clone(context.Background(), "ssh://exemple.invalid/x.git", dir)
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatal(err, time.Since(start))
	}
	if !strings.Contains(err.Error(), "délai") {
		t.Fatalf("l'erreur ne parle pas du délai : %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("dossier laissé derrière")
	}
}

// A start cut after the worktree was made leaves it on the branch of the old title.
func TestAddWorktreeReplacesALeftoverOnAnotherBranch(t *testing.T) {
	ctx, repo, wt := context.Background(), filepath.Join(t.TempDir(), "repo"), filepath.Join(t.TempDir(), "wt", "12")
	gitops.Clone(ctx, remote(t), repo)
	if err := gitops.AddWorktree(ctx, repo, wt, "newton/12-ancien", "main"); err != nil {
		t.Fatal(err)
	}
	if err := gitops.AddWorktree(ctx, repo, wt, "newton/12-nouveau", "main"); err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command("git", "-C", wt, "branch", "--show-current").Output()
	if strings.TrimSpace(string(out)) != "newton/12-nouveau" {
		t.Fatalf("%s", out)
	}
	if err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", "refs/heads/newton/12-ancien").Run(); err == nil {
		t.Fatal("ancienne branche encore là")
	}
}
