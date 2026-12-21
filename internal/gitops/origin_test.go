package gitops_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"newton/internal/gitops"
)

func TestSameRepo(t *testing.T) {
	const ref = "git@github.com:moi/newton.git"
	for _, u := range []string{
		ref,
		"git@github.com:moi/newton",
		"https://github.com/moi/newton",
		"https://github.com/moi/newton/",
		"https://github.com/moi/newton.git",
		"https://github.com/moi/newton.git/",
		"http://github.com/moi/newton",
		"ssh://git@github.com/moi/newton.git",
		"ssh://git@github.com:22/moi/newton",
		"https://user:jeton@github.com/moi/newton",
		"HTTPS://GitHub.com/Moi/Newton.GIT",
		"git@GitHub.com:MOI/newton",
	} {
		if !gitops.SameRepo(ref, u) || !gitops.SameRepo(u, ref) {
			t.Error("non reconnu :", u)
		}
	}
	for _, u := range []string{
		"", "git@github.com:moi/autre.git", "git@github.com:autre/newton.git", "git@gitlab.com:moi/newton.git",
		"https://github.com/moi/newton-bis", "/moi/newton", "file:///moi/newton",
	} {
		if gitops.SameRepo(ref, u) {
			t.Error("reconnu à tort :", u)
		}
	}
	if !gitops.SameRepo("/srv/Depot.git", "file:///srv/Depot.git/") {
		t.Error("chemin local et file://")
	}
	if gitops.SameRepo("/srv/Depot", "/srv/depot") {
		t.Error("un chemin local garde sa casse")
	}
	if gitops.SameRepo("", "") {
		t.Error("deux adresses vides")
	}
}

func TestOrigin(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	run := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	run("init", "-q")
	if got := gitops.Origin(ctx, dir); got != "" {
		t.Fatal("sans origin :", got)
	}
	run("remote", "add", "origin", "git@github.com:moi/newton.git")
	if got := gitops.Origin(ctx, dir); got != "git@github.com:moi/newton.git" {
		t.Fatal(got)
	}
	for _, d := range []string{"", filepath.Join(dir, "absent")} {
		if got := gitops.Origin(ctx, d); got != "" {
			t.Fatal(d, got)
		}
	}
}
