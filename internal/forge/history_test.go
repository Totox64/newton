package forge_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"newton/internal/forge"
)

// node is one commit of a faked GraphQL answer; contexts is the JSON list of its checks, "" for no rollup.
func node(oid, parent, contexts string, more bool) string {
	rollup := "null"
	if contexts != "" {
		rollup = fmt.Sprintf(`{"contexts":{"pageInfo":{"hasNextPage":%t},"nodes":[%s]}}`, more, contexts)
	}
	parents := ""
	if parent != "" {
		parents = fmt.Sprintf(`{"oid":%q}`, parent)
	}
	return fmt.Sprintf(`{"oid":%q,"parents":{"nodes":[%s]},"statusCheckRollup":%s}`, oid, parents, rollup)
}

func answer(nodes ...string) string {
	return `{"data":{"repository":{"object":{"history":{"nodes":[` + strings.Join(nodes, ",") + `]}}}}}`
}

// run is a CheckRun of the workflow "CI" on push.
func run(id int, name, status, conclusion, suite string) string {
	b, _ := json.Marshal(map[string]any{"__typename": "CheckRun", "databaseId": id, "name": name, "status": status,
		"conclusion": conclusion, "detailsUrl": fmt.Sprintf("https://github.com/a/b/actions/runs/%d", id),
		"checkSuite": map[string]any{"status": suite, "app": map[string]any{"slug": "github-actions"},
			"workflowRun": map[string]any{"event": "push", "workflow": map[string]any{"name": "CI"}}}})
	return string(b)
}

func done(id int, name, conclusion string) string {
	return run(id, name, "COMPLETED", conclusion, "COMPLETED")
}

func buckets(c forge.CommitChecks) []string {
	var out []string
	for _, k := range c.Checks {
		out = append(out, k.Name+"="+k.Bucket)
	}
	return out
}

func TestHistoryBuckets(t *testing.T) {
	for name, c := range map[string]struct {
		contexts string
		want     []string
	}{
		"vert":              {done(1, "test", "SUCCESS"), []string{"test=pass"}},
		"rouge":             {done(1, "test", "FAILURE"), []string{"test=fail"}},
		"délai":             {done(1, "test", "TIMED_OUT"), []string{"test=fail"}},
		"inconnue":          {done(1, "test", "SOMETHING_NEW"), []string{"test=fail"}},
		"annulé":            {done(1, "test", "CANCELLED"), []string{"test=cancel"}},
		"en cours":          {run(1, "test", "IN_PROGRESS", "", "IN_PROGRESS"), []string{"test=pending"}},
		"sauté":             {done(1, "test", "SKIPPED") + "," + done(2, "lint", "NEUTRAL"), []string{"test=skipping", "lint=skipping"}},
		"sans contrôle":     {"", nil},
		"relancé":           {done(5, "test", "FAILURE") + "," + done(9, "test", "SUCCESS"), []string{"test=pass"}},
		"suite non finie":   {run(1, "test", "COMPLETED", "SUCCESS", "IN_PROGRESS"), []string{"test=pending"}},
		"statut ancien":     {`{"__typename":"StatusContext","context":"ext","state":"ERROR","targetUrl":"u"}`, []string{"ext=fail"}},
		"statut en attente": {`{"__typename":"StatusContext","context":"ext","state":"PENDING","targetUrl":"u"}`, []string{"ext=pending"}},
		"statut réussi":     {`{"__typename":"StatusContext","context":"ext","state":"SUCCESS","targetUrl":"u"}`, []string{"ext=pass"}},
	} {
		g, _ := gh(t, map[string]string{"api-graphql.out": answer(node("aaa", "", c.contexts, false))})
		got, err := g.History(bg, t.TempDir(), "aaa")
		if err != nil || len(got) != 1 || got[0].SHA != "aaa" || got[0].Truncated || !slices.Equal(buckets(got[0]), c.want) {
			t.Error(name, got, err)
		}
	}
}

// Only first parents are commits of main: a commit inside a merged branch is left out.
func TestHistoryFollowsFirstParentsOnly(t *testing.T) {
	g, rec := gh(t, map[string]string{"api-graphql.out": answer(
		node("merge", "base", done(1, "test", "SUCCESS"), false),
		node("inbranch", "base", done(2, "test", "FAILURE"), false),
		node("base", "old", done(3, "test", "SUCCESS"), true))})
	got, err := g.History(bg, t.TempDir(), "merge")
	if err != nil || len(got) != 2 || got[0].SHA != "merge" || got[1].SHA != "base" || got[0].Truncated || !got[1].Truncated {
		t.Fatal(got, err)
	}
	if got[0].Checks[0].Link != "https://github.com/a/b/actions/runs/1" {
		t.Fatal(got[0].Checks)
	}
	c := calls(t, rec)
	if len(c) != 1 || !has(c[0].Args, "api", "graphql") || !has(c[0].Args, "-F", "owner={owner}") ||
		!has(c[0].Args, "-F", "name={repo}") || !has(c[0].Args, "-f", "oid=merge") {
		t.Fatal(c)
	}
}

func TestHistoryErrors(t *testing.T) {
	for name, answers := range map[string]map[string]string{
		"JSON invalide":  {"api-graphql.out": "pas du JSON"},
		"commit inconnu": {"api-graphql.out": `{"data":{"repository":{"object":null}}}`},
		"tête absente":   {"api-graphql.out": answer(node("zzz", "", "", false))},
		"gh en échec":    {"api-graphql.code": "1", "api-graphql.err": "not logged in"},
	} {
		g, _ := gh(t, answers)
		if got, err := g.History(bg, t.TempDir(), "aaa"); err == nil {
			t.Error(name, got)
		}
	}
	if _, err := (forge.GitHub{Bin: "/nulle/part/gh"}).History(bg, t.TempDir(), "aaa"); err == nil {
		t.Error("gh absent")
	}
}
