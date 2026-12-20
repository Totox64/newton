package engine

import (
	"context"
	"strings"

	"newton/internal/gitops"
	"newton/internal/guard"
	"newton/internal/store"
)

// changes liste les fichiers que les commits du ticket changent par rapport à la branche principale.
func (e *Engine) changes(ctx context.Context, p store.Project, t store.Ticket) ([]gitops.Change, error) {
	return gitops.ChangedFiles(ctx, e.worktreeDir(p, t.ID), "origin/"+p.DefaultBranch)
}

// ciCheck dit si les commits du ticket touchent la configuration de la CI : files liste ces fichiers
// (vide sinon), hash est l'empreinte de leur diff, à comparer à celle que l'utilisateur a autorisée.
func (e *Engine) ciCheck(ctx context.Context, p store.Project, t store.Ticket) (hash, files string, err error) {
	changes, err := e.changes(ctx, p, t)
	if err != nil {
		return "", "", err
	}
	paths := guard.CIFiles(changes)
	if len(paths) == 0 {
		return "", "", nil
	}
	hash, err = gitops.DiffHash(ctx, e.worktreeDir(p, t.ID), "origin/"+p.DefaultBranch, paths)
	return hash, strings.Join(paths, ", "), err
}

// touchedTests liste les tests existants que les commits du ticket modifient ou suppriment.
func (e *Engine) touchedTests(ctx context.Context, p store.Project, t store.Ticket) ([]string, error) {
	changes, err := e.changes(ctx, p, t)
	if err != nil {
		return nil, err
	}
	return guard.TouchedTests(changes), nil
}

// unjustified rend les tests de la liste que la revue ne cite pas.
func unjustified(tests []string, review string) []string {
	var out []string
	for _, p := range tests {
		if !strings.Contains(review, p) {
			out = append(out, p)
		}
	}
	return out
}
