package forge

import (
	"context"

	"newton/internal/gitops"
)

// Local intègre un ticket dans un dépôt distant local, sans plateforme : pas de PR, pas de CI.
// Il sert aux tests et à l'instance de test.
type Local struct{}

func (Local) OpenPR(context.Context, string, string, string, string, string) (PR, error) {
	return PR{}, nil
}

func (Local) Status(ctx context.Context, repoDir string, _ PR, branch, base string) (Status, error) {
	if err := gitops.Fetch(ctx, repoDir); err != nil {
		return Status{}, err
	}
	head, err := gitops.RevParse(ctx, repoDir, branch)
	if err != nil {
		return Status{}, err
	}
	conflict, err := gitops.Conflicts(ctx, repoDir, base, branch)
	if err != nil {
		return Status{}, err
	}
	s := Status{State: "OPEN", Mergeable: "MERGEABLE", HeadSHA: head, NoCI: true}
	if conflict {
		s.Mergeable = "CONFLICTING"
	}
	return s, nil
}

func (Local) FailedLogs(context.Context, string, []Check) (string, error) { return "", nil }

// Rerun is never called: a local remote has no check.
func (Local) Rerun(context.Context, string, []Check) error { return nil }

func (Local) Merge(ctx context.Context, repoDir string, _ PR, branch, base, _, _, title string) error {
	return gitops.SquashMerge(ctx, repoDir, base, branch, title)
}

// A local remote has no pull request: nothing to merge on demand, no discussion.
func (Local) AutoMerge(context.Context, string, PR, string, string) (string, error) { return "", nil }

func (Local) Threads(context.Context, string, PR) ([]Thread, error) { return nil, nil }

func (Local) Reply(context.Context, string, string, string) error { return nil }

func (Local) Reviews(context.Context, string, PR) ([]Thread, error) { return nil, nil }

func (Local) Comment(context.Context, string, PR, string) error { return nil }

func (Local) Close(context.Context, string, PR) error { return nil }

func (Local) PRState(context.Context, string, PR) (string, error) { return "", nil }
