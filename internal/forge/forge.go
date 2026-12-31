// Package forge opens pull requests, reads their CI and discussions and asks for their merge, on GitHub through gh
// or, for a local remote, merges directly with git.
package forge

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
)

// PR est une pull request. Number vaut 0 pour une intégration locale.
type PR struct {
	Number int
	URL    string
}

// Check est un contrôle de CI d'une PR.
type Check struct {
	Name   string
	Bucket string // pass, fail, pending, skipping ou cancel
	Link   string
}

// Status est l'état d'une PR.
type Status struct {
	State     string // OPEN, MERGED ou CLOSED
	Mergeable string // MERGEABLE, CONFLICTING ou UNKNOWN
	HeadSHA   string // commit de tête lu en même temps que les contrôles
	Checks    []Check
	NoCI      bool // la plateforme n'a aucune CI (dépôt local) : inutile d'attendre des contrôles
}

// ExternalCheckError reports a failed check that Newton cannot run again: it does not come from GitHub Actions.
type ExternalCheckError struct{ Name string }

func (e ExternalCheckError) Error() string { return "contrôle externe « " + e.Name + " »" }

// Forge cache la plateforme qui héberge le dépôt.
type Forge interface {
	// OpenPR ouvre la PR de branch vers base, ou rend celle déjà ouverte pour cette branche.
	OpenPR(ctx context.Context, repoDir, branch, base, title, body string) (PR, error)
	Status(ctx context.Context, repoDir string, pr PR, branch, base string) (Status, error)
	// FailedLogs rend la fin des journaux des contrôles en échec : 200 lignes et 20 000 caractères au plus.
	FailedLogs(ctx context.Context, repoDir string, checks []Check) (string, error)
	// Rerun runs the failed checks again, and only them. It asks nothing if one of them cannot be rerun.
	Rerun(ctx context.Context, repoDir string, checks []Check) error
	// AutoMerge asks the platform to merge the pull request by itself; refusal says why it declines.
	AutoMerge(ctx context.Context, repoDir string, pr PR, method, title string) (refusal string, err error)
	// Threads returns the discussion threads of the pull request.
	Threads(ctx context.Context, repoDir string, pr PR) ([]Thread, error)
	// Reply posts body in a discussion thread, without resolving it.
	Reply(ctx context.Context, repoDir, threadID, body string) error
	// Reviews returns the summaries of the reviews of the pull request, each as a thread whose ReviewedAt is set, then
	// its general comments, each as a thread whose CommentedAt is set.
	Reviews(ctx context.Context, repoDir string, pr PR) ([]Thread, error)
	// Comment posts body as a general comment of the pull request.
	Comment(ctx context.Context, repoDir string, pr PR, body string) error
	Close(ctx context.Context, repoDir string, pr PR) error
	// PRState rend l'état de la PR (OPEN, MERGED ou CLOSED) sans lire ses contrôles ; "" s'il n'y a pas de PR.
	PRState(ctx context.Context, repoDir string, pr PR) (string, error)
}

// Merger is a platform on which Newton merges itself: a local remote only. On GitHub, the merge is left to GitHub.
type Merger interface {
	// Merge merges the branch, only if its head is still headSHA.
	Merge(ctx context.Context, repoDir string, pr PR, branch, base, method, headSHA, title string) error
}

// For choisit la plateforme d'un dépôt distant : locale pour un chemin absolu ou une adresse file://, GitHub sinon.
func For(remoteURL, ghBin string) Forge {
	if filepath.IsAbs(remoteURL) || strings.HasPrefix(remoteURL, "file://") {
		return Local{}
	}
	return GitHub{Bin: ghBin}
}

const (
	maxLogLines = 200
	maxLogChars = 20_000
)

// ansi repère les séquences de couleur et de mise en forme des terminaux.
var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// tailLog garde la fin d'un journal, sans codes de couleur : 200 lignes et 20 000 caractères au plus.
func tailLog(s string) string {
	s = strings.TrimRight(ansi.ReplaceAllString(s, ""), "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > maxLogLines {
		lines = lines[len(lines)-maxLogLines:]
	}
	s = strings.Join(lines, "\n")
	if r := []rune(s); len(r) > maxLogChars {
		s = string(r[len(r)-maxLogChars:])
	}
	return s
}
