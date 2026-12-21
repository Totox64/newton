package self_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"newton/internal/self"
)

// repo crée un dépôt git, avec l'origin donné s'il n'est pas vide.
func repo(t *testing.T, origin string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", origin}} {
		if args[0] == "remote" && origin == "" {
			continue
		}
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	return dir
}

func TestRemoteAndLocal(t *testing.T) {
	ctx := context.Background()
	src := repo(t, "git@github.com:moi/newton.git")
	s := self.New(ctx, src)
	if !s.IsRemote("https://github.com/moi/newton") || s.IsRemote("https://github.com/moi/autre") {
		t.Fatal("adresse distante")
	}
	link := filepath.Join(t.TempDir(), "lien")
	if err := os.Symlink(src, link); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{src, src + "/", "file://" + src, link, repo(t, "https://github.com/moi/newton")} {
		if !s.IsLocal(ctx, p) {
			t.Error("non reconnu :", p)
		}
	}
	for _, p := range []string{"", repo(t, ""), repo(t, "https://github.com/moi/autre"), filepath.Join(src, "absent")} {
		if s.IsLocal(ctx, p) {
			t.Error("reconnu à tort :", p)
		}
	}
}

func TestWithoutSource(t *testing.T) {
	ctx := context.Background()
	noOrigin := repo(t, "")
	for _, dir := range []string{"", filepath.Join(t.TempDir(), "absent"), noOrigin} {
		s := self.New(ctx, dir)
		if s.IsRemote("") || s.IsRemote("git@github.com:moi/newton.git") || s.IsLocal(ctx, noOrigin) || s.IsLocal(ctx, dir) {
			t.Errorf("source %q : un projet est reconnu", dir)
		}
	}
}
