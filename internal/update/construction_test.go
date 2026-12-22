package update_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/update"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

// Le faux projet construit un « newton » qui est un script rendant le commit inscrit.
const fakeMakefile = `build:
	mkdir -p bin
	printf '#!/bin/sh\necho %s\n' "$$(git rev-parse HEAD)" > bin/newton
	chmod +x bin/newton
`

const fakeGoMod = "module faux\n\ngo 1.21\n"

type fakeRepo struct{ origin, user string }

// newRepo crée le dépôt distant et le dépôt de l'utilisateur, avec du travail en cours dedans.
func newRepo(t *testing.T) fakeRepo {
	t.Helper()
	root := t.TempDir()
	r := fakeRepo{origin: filepath.Join(root, "distant.git"), user: filepath.Join(root, "utilisateur")}
	gitRun(t, root, "init", "-q", "--bare", "-b", "main", r.origin)
	r.push(t, map[string]string{"go.mod": fakeGoMod, "Makefile": fakeMakefile})
	gitRun(t, root, "clone", "-q", "--no-hardlinks", r.origin, r.user) // git redate un objet partagé
	os.WriteFile(filepath.Join(r.user, "brouillon.txt"), []byte("travail en cours"), 0o644)
	return r
}

// push pousse un commit sur main depuis un autre clone et rend son numéro.
func (r fakeRepo) push(t *testing.T, files map[string]string) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "w")
	gitRun(t, filepath.Dir(work), "clone", "-q", r.origin, work)
	gitRun(t, work, "checkout", "-q", "-B", "main")
	for name, content := range files {
		os.WriteFile(filepath.Join(work, name), []byte(content), 0o644)
	}
	gitRun(t, work, "add", "-A")
	gitRun(t, work, "commit", "-q", "--allow-empty", "-m", "c")
	gitRun(t, work, "push", "-q", "origin", "main")
	return gitRun(t, work, "rev-parse", "HEAD")
}

// fingerprint résume tout le contenu d'un dépôt : fichiers, index, références.
func fingerprint(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s %v %d %x\n", p, info.Mode(), info.ModTime().UnixNano(), sha256.Sum256(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func TestBuild(t *testing.T) {
	r := newRepo(t)
	d := update.DirOf(t.TempDir())
	b := update.Builder{Dir: d, SourceDir: r.user}
	before := fingerprint(t, r.user)

	first := r.push(t, map[string]string{"a": "1"})
	second := r.push(t, map[string]string{"a": "2"})
	for _, c := range []string{first, second} { // le commit demandé, pas la tête de main
		if err := b.Build(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(d.Exe(c), "version").Output()
		if err != nil || strings.TrimSpace(string(out)) != c {
			t.Fatal(string(out), err)
		}
	}
	if d.Current() != "" {
		t.Fatal("construire ne met pas en service")
	}
	if fingerprint(t, r.user) != before {
		t.Fatal("le dépôt de l'utilisateur a changé")
	}
	// Une version installée depuis le dossier maj/source se reconstruit depuis lui-même.
	third := r.push(t, map[string]string{"a": "3"})
	if err := (update.Builder{Dir: d, SourceDir: d.Source()}).Build(context.Background(), third); err != nil {
		t.Fatal(err)
	}
}

func buildError(t *testing.T, err error) (failed update.BuildError, postponed update.Postponed) {
	t.Helper()
	if err == nil {
		t.Fatal("erreur attendue")
	}
	isFailed, isPostponed := errors.As(err, &failed), errors.As(err, &postponed)
	if isFailed == isPostponed {
		t.Fatalf("ni échec ni report : %v", err)
	}
	return failed, postponed
}

func TestBuildFailureIsAVersionFailure(t *testing.T) {
	r := newRepo(t)
	d := update.DirOf(t.TempDir())
	before := fingerprint(t, r.user)
	bad := r.push(t, map[string]string{"Makefile": "build:\n\t@echo 'undefined: updateView' >&2; exit 1\n"})
	err := update.Builder{Dir: d, SourceDir: r.user}.Build(context.Background(), bad)
	failed, _ := buildError(t, err)
	if !strings.Contains(failed.Output, "undefined: updateView") {
		t.Fatal(failed.Output)
	}
	// Un exécutable qui ne rend pas le commit visé est aussi un échec de la version.
	liar := r.push(t, map[string]string{"Makefile": "build:\n\tmkdir -p bin; printf '#!/bin/sh\\necho autre\\n' > bin/newton; chmod +x bin/newton\n"})
	buildError(t, update.Builder{Dir: d, SourceDir: r.user}.Build(context.Background(), liar))
	if _, err := os.Stat(d.Exe(liar)); err == nil {
		t.Fatal("version refusée mais installée")
	}
	slow := r.push(t, map[string]string{"Makefile": "build:\n\tsleep 60\n"})
	start := time.Now()
	failed, _ = buildError(t, update.Builder{Dir: d, SourceDir: r.user, Timeout: 2 * time.Second}.Build(context.Background(), slow))
	if time.Since(start) > 20*time.Second || !strings.Contains(failed.Output, "délai") {
		t.Fatal("la construction n'a pas été arrêtée", failed.Output)
	}
	if fingerprint(t, r.user) != before {
		t.Fatal("le dépôt de l'utilisateur a changé")
	}
}

func TestBuildIsPostponed(t *testing.T) {
	r := newRepo(t)
	c := r.push(t, map[string]string{"a": "1"})
	d := update.DirOf(t.TempDir())
	if err := os.Rename(r.origin, r.origin+".parti"); err != nil {
		t.Fatal(err)
	}
	_, p := buildError(t, update.Builder{Dir: d, SourceDir: r.user}.Build(context.Background(), c))
	if p.Reason != "Dépôt distant injoignable." {
		t.Fatal(p.Reason)
	}
	if err := os.Rename(r.origin+".parti", r.origin); err != nil {
		t.Fatal(err)
	}

	// Outil absent : le PATH ne contient plus que git.
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	_, p = buildError(t, update.Builder{Dir: d, SourceDir: r.user}.Build(context.Background(), c))
	if !strings.Contains(p.Reason, "introuvable") {
		t.Fatal(p.Reason)
	}
}
