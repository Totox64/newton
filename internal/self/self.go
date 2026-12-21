// Package self reconnaît le dépôt de Newton lui-même, à partir du dossier source inscrit dans l'exécutable.
package self

import (
	"context"
	"os"
	"strings"

	"newton/internal/gitops"
)

// Source est le dossier source de Newton et son dépôt distant, lu une fois. Sans origin, aucun dépôt n'est reconnu.
type Source struct{ dir, origin string }

// New lit l'origin du dossier source. dir peut être vide ou absent.
func New(ctx context.Context, dir string) Source {
	return Source{dir: dir, origin: gitops.Origin(ctx, dir)}
}

// IsRemote dit si l'adresse d'un dépôt est celle de Newton.
func (s Source) IsRemote(address string) bool { return gitops.SameRepo(s.origin, address) }

// IsLocal dit, pour l'instance de test, si un dépôt local est celui de Newton : le dossier source lui-même, ou un
// dépôt qui a le même origin.
func (s Source) IsLocal(ctx context.Context, path string) bool {
	path = strings.TrimPrefix(path, "file://")
	if s.origin == "" || path == "" {
		return false
	}
	a, errA := os.Stat(s.dir)
	b, errB := os.Stat(path)
	if errA == nil && errB == nil && os.SameFile(a, b) {
		return true
	}
	return s.IsRemote(gitops.Origin(ctx, path))
}
