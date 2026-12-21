package update_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"newton/internal/update"
)

// fakeGit répond aux commandes git attendues ; toute autre commande est une erreur du test.
type fakeGit struct {
	remote string
	known  map[string]bool // objets présents localement
	ancest map[string]bool // "a..b" : a est ancêtre de b
	err    error
	calls  []string
}

func (f *fakeGit) run(_ context.Context, dir string, args ...string) (string, error) {
	line := strings.Join(args, " ")
	f.calls = append(f.calls, line)
	switch {
	case f.err != nil:
		return "", f.err
	case line == "ls-remote origin refs/heads/main" && f.remote == "":
		return "", nil // branche absente : git ne rend rien
	case line == "ls-remote origin refs/heads/main":
		return f.remote + "\trefs/heads/main\n", nil
	case strings.HasPrefix(line, "cat-file -e "):
		if f.known[strings.TrimSuffix(strings.TrimPrefix(line, "cat-file -e "), "^{commit}")] {
			return "", nil
		}
		return "", errors.New("objet inconnu")
	case strings.HasPrefix(line, "merge-base --is-ancestor "):
		p := strings.Fields(line)
		if f.ancest[p[2]+".."+p[3]] {
			return "", nil
		}
		return "", errors.New("exit status 1")
	}
	return "", errors.New("commande inattendue : " + line)
}

func check(f *fakeGit, commit string) (string, error) {
	return update.Checker{SourceDir: "/src", Commit: commit, Git: f.run}.Check(context.Background())
}

func TestCheckSameCommit(t *testing.T) {
	if got, err := check(&fakeGit{remote: "aaa"}, "aaa"); got != "" || err != nil {
		t.Fatal(got, err)
	}
}

func TestCheckNewerOnMain(t *testing.T) {
	if got, err := check(&fakeGit{remote: "bbb"}, "aaa"); got != "bbb" || err != nil {
		t.Fatal(got, err)
	}
	// Connu localement mais pas ancêtre : main a avancé.
	if got, _ := check(&fakeGit{remote: "bbb", known: map[string]bool{"bbb": true}}, "aaa"); got != "bbb" {
		t.Fatal(got)
	}
}

// Review Focus 5 : construit depuis une branche en avance sur main, pas d'avis.
func TestCheckBuiltFromBranchAhead(t *testing.T) {
	f := &fakeGit{remote: "bbb", known: map[string]bool{"bbb": true}, ancest: map[string]bool{"bbb..aaa": true}}
	if got, err := check(f, "aaa"); got != "" || err != nil {
		t.Fatal(got, err)
	}
}

func TestCheckUnknownBuild(t *testing.T) {
	f := &fakeGit{remote: "bbb"}
	if got, err := check(f, ""); got != "" || err != nil || len(f.calls) != 0 {
		t.Fatal(got, err, f.calls)
	}
	if got, _ := (update.Checker{Commit: "aaa", Git: f.run}).Check(context.Background()); got != "" || len(f.calls) != 0 {
		t.Fatal("sans dossier source", got)
	}
}

func TestCheckNetworkError(t *testing.T) {
	if got, err := check(&fakeGit{err: errors.New("pas de réseau")}, "aaa"); got != "" || err == nil {
		t.Fatal(got, err)
	}
	// Réponse vide (branche absente) : pas d'avis, pas d'erreur visible.
	if got, _ := check(&fakeGit{remote: ""}, "aaa"); got != "" {
		t.Fatal(got)
	}
}

func TestNotice(t *testing.T) {
	var n update.Notice
	if n.Get() != "" {
		t.Fatal("avis par défaut")
	}
	n.Set("bbb")
	if n.Get() != "bbb" {
		t.Fatal(n.Get())
	}
}
