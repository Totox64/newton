package forge_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"newton/internal/forge"
	"newton/internal/gitops"
)

var (
	bg     = context.Background()
	fakeGh string
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakegh-*")
	if err != nil {
		panic(err)
	}
	fakeGh = filepath.Join(dir, "gh")
	if out, err := exec.Command("go", "build", "-o", fakeGh, "newton/cmd/fakegh").CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// gh prépare un faux gh : answers associe un nom de fichier de réponse (pr-list.out, pr-checks.code…) à son contenu.
// Rend le forge et le dossier des enregistrements.
func gh(t *testing.T, answers map[string]string) (forge.GitHub, string) {
	t.Helper()
	dir, rec := t.TempDir(), t.TempDir()
	for name, content := range answers {
		os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
	}
	t.Setenv("FAKEGH_DIR", dir)
	t.Setenv("FAKEGH_RECORD_DIR", rec)
	return forge.GitHub{Bin: fakeGh}, rec
}

type call struct {
	Args           []string
	Stdin          string
	Pid            int
	PromptDisabled string `json:"prompt_disabled"`
}

func calls(t *testing.T, rec string) []call {
	t.Helper()
	var out []call
	for i := 1; ; i++ {
		b, err := os.ReadFile(filepath.Join(rec, fmt.Sprintf("%d.json", i)))
		if err != nil {
			return out
		}
		var c call
		json.Unmarshal(b, &c)
		out = append(out, c)
	}
}

func has(args []string, seq ...string) bool {
	for i := range args {
		if i+len(seq) <= len(args) && slices.Equal(args[i:i+len(seq)], seq) {
			return true
		}
	}
	return false
}

func TestOpenPRReusesExisting(t *testing.T) {
	g, rec := gh(t, map[string]string{"pr-list.out": `[{"number":4,"url":"https://github.com/a/b/pull/4"}]`})
	pr, err := g.OpenPR(bg, t.TempDir(), "newton/1-x", "main", "#1 X", "corps")
	if err != nil || pr.Number != 4 || pr.URL != "https://github.com/a/b/pull/4" {
		t.Fatal(pr, err)
	}
	for _, c := range calls(t, rec) {
		if has(c.Args, "pr", "create") {
			t.Fatal("PR créée alors qu'une existe")
		}
	}
}

func TestOpenPRCreates(t *testing.T) {
	g, rec := gh(t, map[string]string{"pr-list.out": `[]`, "pr-create.out": "https://github.com/a/b/pull/12\n"})
	pr, err := g.OpenPR(bg, t.TempDir(), "newton/1-x", "main", "#1 X", "Le corps\nde la PR")
	if err != nil || pr.Number != 12 || pr.URL != "https://github.com/a/b/pull/12" {
		t.Fatal(pr, err)
	}
	cs := calls(t, rec)
	if len(cs) != 2 || !has(cs[0].Args, "--head", "newton/1-x") || !has(cs[0].Args, "--state", "open") {
		t.Fatalf("%+v", cs)
	}
	c := cs[1]
	if !has(c.Args, "pr", "create") || !has(c.Args, "--head", "newton/1-x") || !has(c.Args, "--base", "main") ||
		!has(c.Args, "--title", "#1 X") || c.Stdin != "Le corps\nde la PR" || c.PromptDisabled != "1" {
		t.Fatalf("%+v", c)
	}
}

func TestStatusReadsChecks(t *testing.T) {
	g, _ := gh(t, map[string]string{
		"pr-view.out":    `{"state":"OPEN","mergeable":"MERGEABLE","headRefOid":"abc"}`,
		"pr-checks.out":  `[{"name":"test","bucket":"pending","link":"https://github.com/a/b/actions/runs/9/job/1"}]`,
		"pr-checks.code": "8",
	})
	s, err := g.Status(bg, t.TempDir(), forge.PR{Number: 7}, "b", "main")
	if err != nil || s.State != "OPEN" || s.Mergeable != "MERGEABLE" || s.HeadSHA != "abc" ||
		len(s.Checks) != 1 || s.Checks[0].Bucket != "pending" || s.Checks[0].Name != "test" {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestStatusNoChecks(t *testing.T) {
	g, _ := gh(t, map[string]string{
		"pr-view.out":    `{"state":"OPEN","mergeable":"MERGEABLE","headRefOid":"abc"}`,
		"pr-checks.err":  "no checks reported on the 'newton/1-x' branch\n",
		"pr-checks.code": "1",
	})
	s, err := g.Status(bg, t.TempDir(), forge.PR{Number: 7}, "b", "main")
	if err != nil || len(s.Checks) != 0 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestStatusError(t *testing.T) {
	g, _ := gh(t, map[string]string{"pr-view.err": "HTTP 401: Bad credentials\n", "pr-view.code": "1"})
	if _, err := g.Status(bg, t.TempDir(), forge.PR{Number: 7}, "b", "main"); err == nil || !strings.Contains(err.Error(), "Bad credentials") {
		t.Fatal(err)
	}
}

func TestFailedLogs(t *testing.T) {
	var long strings.Builder
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&long, "ligne %d\n", i)
	}
	g, rec := gh(t, map[string]string{"run-view.1.out": "erreur du run 9\n", "run-view.2.out": long.String()})
	logs, err := g.FailedLogs(bg, t.TempDir(), []forge.Check{
		{Name: "test", Bucket: "fail", Link: "https://github.com/a/b/actions/runs/9/job/1"},
		{Name: "lint", Bucket: "fail", Link: "https://github.com/a/b/actions/runs/9/job/2"},
		{Name: "build", Bucket: "cancel", Link: "https://github.com/a/b/actions/runs/11/job/3"},
		{Name: "ok", Bucket: "pass", Link: "https://github.com/a/b/actions/runs/12/job/4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cs := calls(t, rec)
	if len(cs) != 2 || !has(cs[0].Args, "run", "view", "9", "--log-failed") || !has(cs[1].Args, "run", "view", "11", "--log-failed") {
		t.Fatalf("%+v", cs)
	}
	if !strings.Contains(logs, "ligne 500") || strings.Contains(logs, "ligne 1\n") || strings.Count(logs, "\n") > 200 {
		t.Fatalf("journaux mal tronqués (%d lignes)", strings.Count(logs, "\n"))
	}
}

func TestMergeMatchesHead(t *testing.T) {
	g, rec := gh(t, nil)
	if err := g.Merge(bg, t.TempDir(), forge.PR{Number: 7}, "b", "main", "squash", "abc", "#1 X"); err != nil {
		t.Fatal(err)
	}
	if err := g.Merge(bg, t.TempDir(), forge.PR{Number: 7}, "b", "main", "rebase", "abc", "#1 X"); err != nil {
		t.Fatal(err)
	}
	cs := calls(t, rec)
	if !has(cs[0].Args, "pr", "merge", "7", "--squash", "--match-head-commit", "abc") || !has(cs[1].Args, "--rebase") {
		t.Fatalf("%+v", cs)
	}
}

func TestMergeSubject(t *testing.T) {
	g, rec := gh(t, nil)
	for _, m := range []string{"squash", "merge", "rebase"} {
		if err := g.Merge(bg, t.TempDir(), forge.PR{Number: 7}, "b", "main", m, "abc", "#7 Titre"); err != nil {
			t.Fatal(err)
		}
	}
	cs := calls(t, rec)
	if !has(cs[0].Args, "--subject", "#7 Titre") || !has(cs[1].Args, "--subject", "#7 Titre") || slices.Contains(cs[2].Args, "--subject") {
		t.Fatalf("%+v", cs)
	}
}

func TestPRStateReadsOnlyTheState(t *testing.T) {
	g, rec := gh(t, map[string]string{"pr-view.out": `{"state":"OPEN"}`})
	st, err := g.PRState(bg, t.TempDir(), forge.PR{Number: 7})
	if err != nil || st != "OPEN" {
		t.Fatal(st, err)
	}
	cs := calls(t, rec)
	if len(cs) != 1 || !has(cs[0].Args, "pr", "view", "7") || !has(cs[0].Args, "--json", "state") {
		t.Fatalf("%+v", cs)
	}
}

func TestClose(t *testing.T) {
	g, rec := gh(t, nil)
	if err := g.Close(bg, t.TempDir(), forge.PR{Number: 7}); err != nil {
		t.Fatal(err)
	}
	if cs := calls(t, rec); !has(cs[0].Args, "pr", "close", "7") {
		t.Fatalf("%+v", cs)
	}
}

func TestGhTimeout(t *testing.T) {
	g, rec := gh(t, map[string]string{"pr-view.out": "{}"})
	t.Setenv("FAKEGH_SLEEP_MS", "5000")
	g.Timeout = 300 * time.Millisecond
	start := time.Now()
	_, err := g.Status(bg, t.TempDir(), forge.PR{Number: 7}, "b", "main")
	if err == nil || !strings.Contains(err.Error(), "délai") || time.Since(start) > 4*time.Second {
		t.Fatal(err, time.Since(start))
	}
	time.Sleep(100 * time.Millisecond)
	if cs := calls(t, rec); len(cs) == 0 || syscall.Kill(cs[0].Pid, 0) == nil {
		t.Fatal("le faux gh tourne encore")
	}
}

func TestForChoosesLocal(t *testing.T) {
	for _, u := range []string{"/tmp/x.git", "file:///tmp/x.git"} {
		if _, ok := forge.For(u, "gh").(forge.Local); !ok {
			t.Errorf("%s : forge local attendu", u)
		}
	}
	for _, u := range []string{"git@github.com:a/b.git", "https://github.com/a/b"} {
		if g, ok := forge.For(u, "mon-gh").(forge.GitHub); !ok || g.Bin != "mon-gh" {
			t.Errorf("%s : GitHub attendu", u)
		}
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

func commit(t *testing.T, dir, name, content string) {
	t.Helper()
	os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-m", name)
}

func TestLocalForge(t *testing.T) {
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t")
	}
	src, bare := t.TempDir(), filepath.Join(t.TempDir(), "r.git")
	git(t, src, "init", "-b", "main")
	commit(t, src, "a.txt", "a\n")
	git(t, src, "clone", "--bare", src, bare)
	repo := filepath.Join(t.TempDir(), "repo")
	if _, err := gitops.Clone(bg, bare, repo); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(t.TempDir(), "wt")
	gitops.AddWorktree(bg, repo, wt, "newton/1-x", "main")
	commit(t, wt, "b.txt", "b\n")
	f := forge.For(bare, "gh")
	pr, err := f.OpenPR(bg, repo, "newton/1-x", "main", "#1 X", "")
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.Status(bg, repo, pr, "newton/1-x", "main")
	if err != nil || s.State != "OPEN" || s.Mergeable != "MERGEABLE" || len(s.Checks) != 0 || !s.NoCI || s.HeadSHA != git(t, wt, "rev-parse", "HEAD") {
		t.Fatalf("%+v %v", s, err)
	}
	// Conflit : main distant change a.txt pendant que la branche le change aussi.
	other := filepath.Join(t.TempDir(), "other")
	git(t, "", "clone", bare, other)
	commit(t, other, "a.txt", "main\n")
	git(t, other, "push", "origin", "main")
	commit(t, wt, "a.txt", "branche\n")
	if s, _ := f.Status(bg, repo, pr, "newton/1-x", "main"); s.Mergeable != "CONFLICTING" {
		t.Fatalf("%+v", s)
	}
	git(t, wt, "reset", "--hard", "HEAD~1")
	if err := f.Merge(bg, repo, pr, "newton/1-x", "main", "squash", s.HeadSHA, "#1 X"); err != nil {
		t.Fatal(err)
	}
	if got := git(t, bare, "show", "main:b.txt"); got != "b" {
		t.Fatal(got)
	}
	// Une seconde fusion (reprise après un arrêt) ne casse rien.
	if err := f.Merge(bg, repo, pr, "newton/1-x", "main", "squash", s.HeadSHA, "#1 X"); err != nil {
		t.Fatal("seconde fusion :", err)
	}
	if err := f.Close(bg, repo, pr); err != nil {
		t.Fatal(err)
	}
}

func TestFailedLogsStripsColors(t *testing.T) {
	g, _ := gh(t, map[string]string{"run-view.out": "test\t\x1b[36;1mgo test ./...\x1b[0m\n--- FAIL: TestAdd\n"})
	logs, err := g.FailedLogs(bg, t.TempDir(), []forge.Check{{Name: "test", Bucket: "fail", Link: "https://github.com/a/b/actions/runs/9/job/1"}})
	if err != nil || strings.Contains(logs, "\x1b") || !strings.Contains(logs, "go test ./...") {
		t.Fatalf("%q %v", logs, err)
	}
}

func TestFailedLogsKeepsOtherRuns(t *testing.T) {
	g, _ := gh(t, map[string]string{"run-view.1.err": "run 9 is still in progress\n", "run-view.1.code": "1", "run-view.2.out": "erreur du run 11\n"})
	logs, err := g.FailedLogs(bg, t.TempDir(), []forge.Check{
		{Name: "test", Bucket: "fail", Link: "https://github.com/a/b/actions/runs/9/job/1"},
		{Name: "lint", Bucket: "fail", Link: "https://github.com/a/b/actions/runs/11/job/2"},
	})
	if err != nil || !strings.Contains(logs, "erreur du run 11") || !strings.Contains(logs, "still in progress") {
		t.Fatalf("%q %v", logs, err)
	}
}

func TestRerunFailedOnly(t *testing.T) {
	g, rec := gh(t, nil)
	err := g.Rerun(bg, t.TempDir(), []forge.Check{
		{Name: "test", Bucket: "fail", Link: "https://github.com/a/b/actions/runs/9/job/1"},
		{Name: "lint", Bucket: "fail", Link: "https://github.com/a/b/actions/runs/9/job/2"},
		{Name: "build", Bucket: "cancel", Link: "https://github.com/a/b/actions/runs/11/job/3"},
		{Name: "ok", Bucket: "pass", Link: "https://github.com/a/b/actions/runs/12/job/4"},
		{Name: "externe-vert", Bucket: "pass", Link: "https://ci.example.com/1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cs := calls(t, rec)
	if len(cs) != 2 || !has(cs[0].Args, "run", "rerun", "9", "--failed") || !has(cs[1].Args, "run", "rerun", "11", "--failed") {
		t.Fatalf("%+v", cs)
	}
}

// A single external check among the failed ones: nothing is asked, the CI could not turn green.
func TestRerunExternalCheck(t *testing.T) {
	g, rec := gh(t, nil)
	err := g.Rerun(bg, t.TempDir(), []forge.Check{
		{Name: "test", Bucket: "fail", Link: "https://github.com/a/b/actions/runs/9/job/1"},
		{Name: "sonar", Bucket: "fail", Link: "https://ci.example.com/2"},
	})
	var ext forge.ExternalCheckError
	if !errors.As(err, &ext) || ext.Name != "sonar" {
		t.Fatal(err)
	}
	if cs := calls(t, rec); len(cs) != 0 {
		t.Fatalf("%+v", cs)
	}
}

func TestRerunRefused(t *testing.T) {
	g, rec := gh(t, map[string]string{"run-rerun.err": "HTTP 403: Resource not accessible\n", "run-rerun.code": "1"})
	err := g.Rerun(bg, t.TempDir(), []forge.Check{
		{Name: "test", Bucket: "fail", Link: "https://github.com/a/b/actions/runs/9/job/1"},
		{Name: "lint", Bucket: "fail", Link: "https://github.com/a/b/actions/runs/11/job/2"},
	})
	var ext forge.ExternalCheckError
	if err == nil || errors.As(err, &ext) || !strings.Contains(err.Error(), "403") {
		t.Fatal(err)
	}
	if cs := calls(t, rec); len(cs) != 1 {
		t.Fatalf("%+v", cs)
	}
}
