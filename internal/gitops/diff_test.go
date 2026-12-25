package gitops_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/gitops"
)

var bg = context.Background()

// identity donne une identité git aux commits faits par les tests et par gitops.
func identity(t *testing.T) {
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@t")
	}
}

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ticketRepo clone un dépôt distant qui a déjà a.txt, b.txt et c.txt, et ouvre le worktree d'un ticket.
func ticketRepo(t *testing.T) (bare, repo, wt string) {
	t.Helper()
	identity(t)
	bare = remote(t)
	seed := filepath.Join(t.TempDir(), "seed")
	sh(t, "", "clone", bare, seed)
	for _, f := range []string{"a.txt", "b.txt", "c.txt"} {
		write(t, seed, f, f+"\n")
	}
	sh(t, seed, "add", ".")
	sh(t, seed, "commit", "-m", "fichiers")
	sh(t, seed, "push", "origin", "main")
	repo = filepath.Join(t.TempDir(), "repo")
	if _, err := gitops.Clone(bg, bare, repo); err != nil {
		t.Fatal(err)
	}
	wt = filepath.Join(t.TempDir(), "wt")
	if err := gitops.AddWorktree(bg, repo, wt, "newton/1-x", "main"); err != nil {
		t.Fatal(err)
	}
	return bare, repo, wt
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	sh(t, dir, "add", "-A")
	sh(t, dir, "commit", "-m", msg)
}

func TestChangedFiles(t *testing.T) {
	_, _, wt := ticketRepo(t)
	write(t, wt, "nouveau.txt", "n\n")
	write(t, wt, "a.txt", "a modifié\n")
	os.Remove(filepath.Join(wt, "b.txt"))
	sh(t, wt, "mv", "c.txt", "d.txt")
	commitAll(t, wt, "changements")
	write(t, wt, "README.md", "pas commité\n")
	got, err := gitops.ChangedFiles(bg, wt, "origin/main")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]gitops.Change{
		"nouveau.txt": {Status: 'A', Path: "nouveau.txt"},
		"a.txt":       {Status: 'M', Path: "a.txt"},
		"b.txt":       {Status: 'D', Path: "b.txt"},
		"d.txt":       {Status: 'R', Path: "d.txt", OldPath: "c.txt"},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for _, c := range got {
		if w, ok := want[c.Path]; !ok || w != c {
			t.Errorf("inattendu : %+v", c)
		}
	}
}

func TestDiffHash(t *testing.T) {
	_, _, wt := ticketRepo(t)
	if h, err := gitops.DiffHash(bg, wt, "origin/main", nil); err != nil || h != "" {
		t.Fatal(h, err)
	}
	write(t, wt, "a.txt", "v1\n")
	commitAll(t, wt, "v1")
	h1, _ := gitops.DiffHash(bg, wt, "origin/main", []string{"a.txt"})
	h1bis, _ := gitops.DiffHash(bg, wt, "origin/main", []string{"a.txt"})
	if len(h1) != 64 || h1 != h1bis {
		t.Fatal(h1, h1bis)
	}
	write(t, wt, "b.txt", "autre\n")
	commitAll(t, wt, "autre fichier")
	if h, _ := gitops.DiffHash(bg, wt, "origin/main", []string{"a.txt"}); h != h1 {
		t.Fatal("un autre fichier change l'empreinte")
	}
	write(t, wt, "a.txt", "v2\n")
	commitAll(t, wt, "v2")
	if h, _ := gitops.DiffHash(bg, wt, "origin/main", []string{"a.txt"}); h == h1 {
		t.Fatal("empreinte inchangée")
	}
}

func TestAheadAndHead(t *testing.T) {
	_, _, wt := ticketRepo(t)
	if n, err := gitops.Ahead(bg, wt, "origin/main"); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	write(t, wt, "a.txt", "x\n")
	commitAll(t, wt, "1")
	write(t, wt, "a.txt", "y\n")
	commitAll(t, wt, "2")
	if n, _ := gitops.Ahead(bg, wt, "origin/main"); n != 2 {
		t.Fatal(n)
	}
	if h, err := gitops.Head(bg, wt); err != nil || h != sh(t, wt, "rev-parse", "HEAD") {
		t.Fatal(h, err)
	}
}

func TestPushAndDeleteRemote(t *testing.T) {
	bare, repo, wt := ticketRepo(t)
	write(t, wt, "a.txt", "x\n")
	commitAll(t, wt, "1")
	if err := gitops.Push(bg, wt, "newton/1-x", ""); err != nil {
		t.Fatal(err)
	}
	pushed := sh(t, wt, "rev-parse", "HEAD")
	if h, err := gitops.RemoteHead(bg, repo, "newton/1-x"); err != nil || h != pushed {
		t.Fatal(h, err)
	}
	if h, _ := gitops.RemoteHead(bg, repo, "absente"); h != "" {
		t.Fatal(h)
	}
	if !strings.Contains(sh(t, bare, "branch"), "newton/1-x") {
		t.Fatal("branche absente du dépôt distant")
	}
	sh(t, wt, "commit", "--amend", "-m", "1 bis")
	if err := gitops.Push(bg, wt, "newton/1-x", "0123456789012345678901234567890123456789"); err == nil {
		t.Fatal("push accepté avec un bail faux")
	}
	if err := gitops.Push(bg, wt, "newton/1-x", pushed); err != nil {
		t.Fatal("push après réécriture :", err)
	}
	if sh(t, bare, "rev-parse", "newton/1-x") != sh(t, wt, "rev-parse", "HEAD") {
		t.Fatal("dépôt distant pas à jour")
	}
	for i := 0; i < 2; i++ {
		if err := gitops.DeleteRemoteBranch(bg, repo, "newton/1-x"); err != nil {
			t.Fatal(i, err)
		}
	}
	if strings.Contains(sh(t, bare, "branch"), "newton/1-x") {
		t.Fatal("branche distante non supprimée")
	}
}

func TestConflicts(t *testing.T) {
	bare, repo, wt := ticketRepo(t)
	write(t, wt, "a.txt", "branche\n")
	write(t, wt, "b.txt", "branche\n")
	commitAll(t, wt, "branche")
	other := filepath.Join(t.TempDir(), "other")
	sh(t, "", "clone", bare, other)
	write(t, other, "c.txt", "main\n")
	commitAll(t, other, "main sans conflit")
	sh(t, other, "push", "origin", "main")
	gitops.Fetch(bg, repo)
	if c, err := gitops.Conflicts(bg, repo, "main", "newton/1-x"); err != nil || c {
		t.Fatal("conflit inventé", c, err)
	}
	write(t, other, "a.txt", "main\n")
	commitAll(t, other, "main en conflit")
	sh(t, other, "push", "origin", "main")
	gitops.Fetch(bg, repo)
	if c, err := gitops.Conflicts(bg, repo, "main", "newton/1-x"); err != nil || !c {
		t.Fatal("conflit non vu", c, err)
	}
}

// git merge-tree also exits with 1 when a ref does not exist: that is an error, not a conflict.
func TestConflictsOnAMissingRef(t *testing.T) {
	_, repo, _ := ticketRepo(t)
	for _, c := range []struct{ name, base, branch string }{
		{"branche principale", "absente", "newton/1-x"},
		{"branche du ticket", "main", "newton/2-absente"},
	} {
		if conflict, err := gitops.Conflicts(bg, repo, c.base, c.branch); err == nil || conflict {
			t.Error(c.name, "absente :", conflict, err)
		}
	}
}

func TestSquashMerge(t *testing.T) {
	bare, repo, wt := ticketRepo(t)
	write(t, wt, "a.txt", "1\n")
	commitAll(t, wt, "1")
	write(t, wt, "e.txt", "2\n")
	commitAll(t, wt, "2")
	before := sh(t, bare, "rev-parse", "main")
	if err := gitops.SquashMerge(bg, repo, "main", "newton/1-x", "#1 Mon ticket"); err != nil {
		t.Fatal(err)
	}
	if parent := sh(t, bare, "rev-parse", "main~1"); parent != before {
		t.Fatal("plus d'un commit ajouté")
	}
	if msg := sh(t, bare, "log", "-1", "--format=%s", "main"); msg != "#1 Mon ticket" {
		t.Fatal(msg)
	}
	if got := sh(t, bare, "show", "main:e.txt"); got != "2" {
		t.Fatal(got)
	}
	if list := sh(t, repo, "worktree", "list"); strings.Count(list, "\n") != 1 {
		t.Fatalf("worktree temporaire resté :\n%s", list)
	}
}

func TestRemoveWorktreeTwice(t *testing.T) {
	_, repo, wt := ticketRepo(t)
	for i := 0; i < 2; i++ {
		if err := gitops.RemoveWorktree(bg, repo, wt, "newton/1-x"); err != nil {
			t.Fatal(i, err)
		}
	}
}

func TestIsAncestor(t *testing.T) {
	_, _, wt := ticketRepo(t)
	write(t, wt, "n.txt", "n\n")
	commitAll(t, wt, "n")
	sha := sh(t, wt, "rev-parse", "HEAD")
	write(t, wt, "m.txt", "m\n")
	commitAll(t, wt, "m")
	check := func(sha string, want bool) {
		t.Helper()
		if got, err := gitops.IsAncestor(bg, wt, sha); err != nil || got != want {
			t.Fatalf("%s : %v %v", sha, got, err)
		}
	}
	check(sha, true)
	check(strings.Repeat("0", 40), false)
	sh(t, wt, "reset", "--hard", "origin/main")
	write(t, wt, "n.txt", "récrit\n")
	commitAll(t, wt, "n bis")
	check(sha, false)
}

func TestChangedSince(t *testing.T) {
	bare, repo, wt := ticketRepo(t)
	write(t, wt, "a.txt", "ticket\n")
	commitAll(t, wt, "ticket")
	head := func() string { return sh(t, wt, "rev-parse", "HEAD") }
	check := func(sha string, want bool) {
		t.Helper()
		if got, err := gitops.ChangedSince(bg, wt, sha, "origin/main"); err != nil || got != want {
			t.Fatalf("%v %v", got, err)
		}
	}
	other := filepath.Join(t.TempDir(), "other")
	sh(t, "", "clone", bare, other)
	mainCommit := func(name, content string) {
		t.Helper()
		write(t, other, name, content)
		commitAll(t, other, name)
		sh(t, other, "push", "origin", "main")
		if err := gitops.Fetch(bg, repo); err != nil {
			t.Fatal(err)
		}
	}
	reviewed := head()
	check(reviewed, false)
	mainCommit("b.txt", "principale\n")
	sh(t, wt, "merge", "--no-edit", "origin/main")
	check(reviewed, false)
	reviewed = head()
	write(t, wt, "c.txt", "correction\n")
	commitAll(t, wt, "correction")
	check(reviewed, true)
	reviewed = head()
	mainCommit("a.txt", "principale\n")
	c := exec.Command("git", "merge", "--no-edit", "origin/main")
	c.Dir = wt
	if out, err := c.CombinedOutput(); err == nil {
		t.Fatalf("conflit attendu : %s", out)
	}
	write(t, wt, "a.txt", "résolu\n")
	commitAll(t, wt, "conflit résolu")
	check(reviewed, true)
}

// Unlike ChangedSince, DiffersFrom counts what comes from the main branch: the tested application contains it too.
func TestDiffersFrom(t *testing.T) {
	bare, repo, wt := ticketRepo(t)
	write(t, wt, "a.txt", "ticket\n")
	commitAll(t, wt, "ticket")
	head := func() string { return sh(t, wt, "rev-parse", "HEAD") }
	check := func(sha string, want bool) {
		t.Helper()
		if got, err := gitops.DiffersFrom(bg, wt, sha); err != nil || got != want {
			t.Fatalf("%v %v", got, err)
		}
	}
	tested := head()
	check(tested, false)
	write(t, wt, "c.txt", "correction\n")
	commitAll(t, wt, "correction")
	check(tested, true)

	tested = head()
	other := filepath.Join(t.TempDir(), "other")
	sh(t, "", "clone", bare, other)
	write(t, other, "b.txt", "principale\n")
	commitAll(t, other, "principale")
	sh(t, other, "push", "origin", "main")
	if err := gitops.Fetch(bg, repo); err != nil {
		t.Fatal(err)
	}
	sh(t, wt, "merge", "--no-edit", "origin/main")
	check(tested, true)
}
