package update

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"newton/internal/forge"
)

// State of the CI of a commit, as shown in the settings.
const (
	CIGreen      = "verte"
	CIRunning    = "en cours"
	CIRed        = "rouge"
	CINone       = "sans contrôle"
	CIUnreadable = "illisible"
)

// CIAppears is how long the CI of a commit may take to show up, counted from when Newton first sees the commit.
const CIAppears = 3 * time.Minute

// History is what is read of the CI of main.
type History struct {
	// Commits are the commits of main missing from the running version, newest first.
	Commits []forge.CommitChecks
	// HasCI says one of the recent commits of main, running version and older included, has a check.
	HasCI bool
}

// candidate is a commit that may be installed, with the state of its CI.
type candidate struct {
	SHA, State string
	Link       string // page of the CI, "" without any check
}

func commitState(c forge.CommitChecks, age time.Duration) string {
	if c.Truncated {
		return CIUnreadable
	}
	if len(c.Checks) == 0 {
		if age < CIAppears {
			return CIRunning
		}
		return CINone
	}
	var passed, failed bool
	for _, k := range c.Checks {
		switch k.Bucket {
		case "pending":
			return CIRunning
		case "fail", "cancel":
			failed = true
		case "pass":
			passed = true
		}
	}
	switch {
	case failed:
		return CIRed
	case passed:
		return CIGreen
	}
	return CINone
}

// candidates gives the state of each commit; age is the time since Newton first saw it.
func candidates(h History, age func(sha string) time.Duration) []candidate {
	out := make([]candidate, 0, len(h.Commits))
	for _, c := range h.Commits {
		out = append(out, candidate{SHA: c.SHA, State: commitState(c, age(c.SHA)), Link: ciLink(c.Checks)})
	}
	return out
}

func ciLink(checks []forge.Check) string {
	for _, k := range checks {
		if k.Bucket == "fail" || k.Bucket == "cancel" {
			return k.Link
		}
	}
	if len(checks) > 0 {
		return checks[0].Link
	}
	return ""
}

// newestGreen is the commit to install, "" if none. Without any CI in the repository, it is the head, once its CI
// had time to show up.
func newestGreen(cs []candidate, hasCI bool) string {
	for _, c := range cs {
		if c.State == CIGreen {
			return c.SHA
		}
	}
	if !hasCI && len(cs) > 0 && cs[0].State == CINone {
		return cs[0].SHA
	}
	return ""
}

func anyRunning(cs []candidate) bool {
	for _, c := range cs {
		if c.State == CIRunning {
			return true
		}
	}
	return false
}

// NewCI reads the CI of main through gh, run in the source repository. It returns nil when there is no CI to read:
// unknown source, or a local remote repository.
func NewCI(sourceDir, commit, ghBin string) func(ctx context.Context, head string) (History, error) {
	if sourceDir == "" || commit == "" {
		return nil
	}
	// An address that cannot be read does not mean a local repository: gh then says why the CI is unreadable.
	url, err := originURL(context.Background(), sourceDir)
	if err == nil && (relativePath(url) || filepath.IsAbs(url) || strings.HasPrefix(url, "file://")) {
		return nil
	}
	gh := forge.GitHub{Bin: ghBin, Timeout: ciTimeout}
	return func(ctx context.Context, head string) (History, error) {
		commits, err := gh.History(ctx, sourceDir, head)
		if err != nil {
			return History{}, err
		}
		var h History
		for _, c := range commits {
			h.HasCI = h.HasCI || len(c.Checks) > 0 || c.Truncated
		}
		for _, c := range commits {
			if included(ctx, realGit, sourceDir, c.SHA, commit) {
				break
			}
			h.Commits = append(h.Commits, c)
		}
		return h, nil
	}
}

// ciTimeout bounds one reading of the CI: the pilot waits for it.
const ciTimeout = 30 * time.Second
