package update_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"newton/internal/update"
)

func buildFakeGh(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "gh")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/fakegh").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	return bin
}

// historyAnswer fakes the GraphQL answer for a line of commits, newest first, each with a successful check.
func historyAnswer(shas []string, withCI bool) string {
	var nodes []string
	for i, sha := range shas {
		parents := []map[string]string{}
		if i+1 < len(shas) {
			parents = append(parents, map[string]string{"oid": shas[i+1]})
		}
		n := map[string]any{"oid": sha, "parents": map[string]any{"nodes": parents}}
		if withCI && i == len(shas)-1 {
			n["statusCheckRollup"] = map[string]any{"contexts": map[string]any{"nodes": []any{
				map[string]string{"__typename": "StatusContext", "context": "ci", "state": "SUCCESS"}}}}
		}
		b, _ := json.Marshal(n)
		nodes = append(nodes, string(b))
	}
	return `{"data":{"repository":{"object":{"history":{"nodes":[` + strings.Join(nodes, ",") + `]}}}}}`
}

// Newton only reads a CI for a remote hosted repository: a local one keeps the previous behaviour, without gh.
func TestNewCILocalRepository(t *testing.T) {
	r := newRepo(t)
	for _, url := range []string{r.origin, "file://" + r.origin, "../distant.git"} {
		gitRun(t, r.user, "remote", "set-url", "origin", url)
		if update.NewCI(r.user, "aaa", "gh") != nil {
			t.Error(url)
		}
	}
	for _, url := range []string{"git@github.com:a/b.git", "https://github.com/a/b.git"} {
		gitRun(t, r.user, "remote", "set-url", "origin", url)
		if update.NewCI(r.user, "aaa", "gh") == nil {
			t.Error(url)
		}
	}
}

func TestNewCICutsAtTheRunningVersion(t *testing.T) {
	bin := buildFakeGh(t)
	r := newRepo(t)
	old := gitRun(t, r.user, "rev-parse", "HEAD")
	running := r.push(t, map[string]string{"a.txt": "1"})
	gitRun(t, r.user, "fetch", "-q", "origin")
	gitRun(t, r.user, "remote", "set-url", "origin", "https://github.com/a/b.git")
	for name, c := range map[string]struct {
		history []string // newest first
		want    []string
	}{
		"jusqu'au commit en service":    {[]string{"c2", "c1", running, old}, []string{"c2", "c1"}},
		"jusqu'à un de ses ancêtres":    {[]string{"c1", old}, []string{"c1"}},
		"version au-delà de la fenêtre": {[]string{"c3", "c2", "c1"}, []string{"c3", "c2", "c1"}},
	} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "api-graphql.out"), []byte(historyAnswer(c.history, true)), 0o644)
		t.Setenv("FAKEGH_DIR", dir)
		h, err := update.NewCI(r.user, running, bin)(context.Background(), c.history[0])
		var got []string
		for _, commit := range h.Commits {
			got = append(got, commit.SHA)
		}
		// The only check is on the oldest commit, older than the running version: the repository still has a CI.
		if err != nil || !slices.Equal(got, c.want) || !h.HasCI {
			t.Error(name, got, h.HasCI, err)
		}
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "api-graphql.out"), []byte(historyAnswer([]string{"c1", running}, false)), 0o644)
	t.Setenv("FAKEGH_DIR", dir)
	if h, err := update.NewCI(r.user, running, bin)(context.Background(), "c1"); err != nil || h.HasCI {
		t.Error("sans CI", h, err)
	}
	os.WriteFile(filepath.Join(dir, "api-graphql.code"), []byte("1"), 0o644)
	if _, err := update.NewCI(r.user, running, bin)(context.Background(), "c1"); err == nil {
		t.Error("gh en échec")
	}
}
