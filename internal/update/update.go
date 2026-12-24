// Package update signale qu'une version plus récente de Newton est sur main, et la met en service.
// Il ne fait que lire le dépôt de l'utilisateur : la construction se fait dans le dossier de données.
package update

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Checker compare le commit de l'exécutable avec main du dépôt distant.
type Checker struct {
	SourceDir string // dépôt source de Newton, inscrit à la construction
	Commit    string // commit de l'exécutable, inscrit à la construction
	// Git lance git dans dir et rend sa sortie. nil = le vrai git.
	Git func(ctx context.Context, dir string, args ...string) (string, error)
}

// Check rend le commit de main s'il contient des commits absents de l'exécutable, sinon "".
// Sans commit ou sans dossier source connus (construction hors du Makefile), rien n'est vérifié.
func (c Checker) Check(ctx context.Context) (string, error) {
	if c.Commit == "" || c.SourceDir == "" {
		return "", nil
	}
	run := c.Git
	if run == nil {
		run = realGit
	}
	out, err := run(ctx, c.SourceDir, "ls-remote", "origin", "refs/heads/main")
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return "", nil
	}
	remote := fields[0]
	if included(ctx, run, c.SourceDir, remote, c.Commit) {
		return "", nil
	}
	return remote, nil
}

// included says the running version commit already contains sha: the same commit, or a build from a branch that is
// ahead of it. An object missing from dir counts as not included.
func included(ctx context.Context, run func(context.Context, string, ...string) (string, error), dir, sha, commit string) bool {
	if sha == commit {
		return true
	}
	if _, err := run(ctx, dir, "cat-file", "-e", sha+"^{commit}"); err != nil {
		return false
	}
	_, err := run(ctx, dir, "merge-base", "--is-ancestor", sha, commit)
	return err == nil
}

func realGit(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	out, err := cmd.Output()
	return string(out), err
}

// Notice garde le dernier commit plus récent trouvé, lisible depuis plusieurs goroutines.
type Notice struct {
	mu  sync.Mutex
	sha string
}

// Set enregistre le commit plus récent ("" : à jour).
func (n *Notice) Set(sha string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sha = sha
}

// Get rend le commit plus récent, "" si l'exécutable est à jour.
func (n *Notice) Get() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.sha
}

// Interval est l'écart entre deux vérifications.
const Interval = 15 * time.Minute
