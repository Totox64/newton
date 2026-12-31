package forge_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"newton/internal/forge"
)

var pr7 = forge.PR{Number: 7}

// variables returns the values passed with -f to a « gh api graphql » call.
func variables(c call) map[string]string {
	out := map[string]string{}
	for i, a := range c.Args {
		if a == "-f" && i+1 < len(c.Args) {
			name, value, _ := strings.Cut(c.Args[i+1], "=")
			out[name] = value
		}
	}
	return out
}

const enabled = `{"data":{"enablePullRequestAutoMerge":{"clientMutationId":null}}}`

func TestAutoMergeAsksGitHub(t *testing.T) {
	for _, method := range []string{"squash", "merge", "rebase"} {
		g, rec := gh(t, map[string]string{"pr-view.out": `{"id":"PR_1"}`, "api-graphql.out": enabled})
		refusal, err := g.AutoMerge(bg, t.TempDir(), pr7, method, "feat: titre")
		if err != nil || refusal != "" {
			t.Fatal(method, refusal, err)
		}
		cs := calls(t, rec)
		if len(cs) != 2 || !has(cs[0].Args, "pr", "view", "7", "--json", "id") || !has(cs[1].Args, "api", "graphql") {
			t.Fatalf("%s : %+v", method, cs)
		}
		v := variables(cs[1])
		title, ok := v["title"]
		if v["id"] != "PR_1" || v["method"] != strings.ToUpper(method) || !strings.Contains(v["query"], "enablePullRequestAutoMerge") {
			t.Fatalf("%s : %v", method, v)
		}
		// A rebase merge creates no merge commit, hence has no title.
		if ok == (method == "rebase") || (ok && title != "feat: titre") {
			t.Fatalf("%s : titre %q, %v", method, title, ok)
		}
		// Newton never merges by itself: « gh pr merge » merges at once a pull request that is already mergeable.
		for _, c := range cs {
			if has(c.Args, "pr", "merge") {
				t.Fatalf("%+v", c)
			}
		}
	}
}

func TestAutoMergeUnknownMethodAsksNothing(t *testing.T) {
	g, rec := gh(t, nil)
	if _, err := g.AutoMerge(bg, t.TempDir(), pr7, "octopus", "t"); err == nil || len(calls(t, rec)) != 0 {
		t.Fatal(err)
	}
}

func TestAutoMergeRefused(t *testing.T) {
	long := strings.Repeat("é", 400)
	for name, c := range map[string]struct{ message, want string }{
		"one line": {`Auto merge is not allowed\nfor this repository`, "Auto merge is not allowed for this repository"},
		"bounded":  {long, strings.Repeat("é", 299) + "…"},
	} {
		g, _ := gh(t, map[string]string{
			"pr-view.1.out":    `{"id":"PR_1"}`,
			"pr-view.2.out":    `{"autoMergeRequest":null}`,
			"api-graphql.out":  `{"data":{"enablePullRequestAutoMerge":null},"errors":[{"message":"` + c.message + `"}]}`,
			"api-graphql.err":  "gh: refused",
			"api-graphql.code": "1",
		})
		refusal, err := g.AutoMerge(bg, t.TempDir(), pr7, "squash", "t")
		if err != nil || refusal != c.want {
			t.Errorf("%s : %q %v", name, refusal, err)
		}
	}
}

// GitHub refuses to enable what is already enabled: that is no refusal.
func TestAutoMergeAlreadyEnabled(t *testing.T) {
	g, rec := gh(t, map[string]string{
		"pr-view.1.out":    `{"id":"PR_1"}`,
		"pr-view.2.out":    `{"autoMergeRequest":{"mergeMethod":"SQUASH"}}`,
		"api-graphql.out":  `{"errors":[{"message":"already enabled"}]}`,
		"api-graphql.code": "1",
	})
	refusal, err := g.AutoMerge(bg, t.TempDir(), pr7, "squash", "t")
	if err != nil || refusal != "" {
		t.Fatal(refusal, err)
	}
	if cs := calls(t, rec); len(cs) != 3 || !has(cs[2].Args, "--json", "autoMergeRequest") {
		t.Fatalf("%+v", cs)
	}
}

// Without an answer of GitHub (network, delay, credentials), it is a failure, not a refusal.
func TestAutoMergeWithoutAnswerFails(t *testing.T) {
	for name, out := range map[string]string{"network": "", "credentials": `{"message":"Bad credentials"}`} {
		g, _ := gh(t, map[string]string{
			"pr-view.out":      `{"id":"PR_1"}`,
			"api-graphql.out":  out,
			"api-graphql.err":  "error connecting to api.github.com",
			"api-graphql.code": "1",
		})
		refusal, err := g.AutoMerge(bg, t.TempDir(), pr7, "squash", "t")
		if err == nil || refusal != "" || !strings.Contains(err.Error(), "api.github.com") {
			t.Errorf("%s : %q %v", name, refusal, err)
		}
	}
}

func page(next string, threads ...string) string {
	return fmt.Sprintf(`{"data":{"node":{"reviewThreads":{"pageInfo":{"hasNextPage":%t,"endCursor":%q},"nodes":[%s]}}}}`,
		next != "", next, strings.Join(threads, ","))
}

func message(id, author, body, state string, mine bool) string {
	return fmt.Sprintf(`{"id":%q,"body":%q,"state":%q,"viewerDidAuthor":%t,"author":{"login":%q}}`, id, body, state, mine, author)
}

func thread(id, position string, total int, messages ...string) string {
	return fmt.Sprintf(`{"id":%q,%s,"comments":{"totalCount":%d,"nodes":[%s]}}`, id, position, total, strings.Join(messages, ","))
}

func TestThreadsReadsEveryPage(t *testing.T) {
	mark := forge.ReplyMark("C1")
	g, rec := gh(t, map[string]string{
		"pr-view.out": `{"id":"PR_1"}`,
		"api-graphql.1.out": page("cur1",
			thread("T1", `"isResolved":false,"path":"a.go","line":3,"originalLine":2`, 103,
				message("C1", "ana", "pourquoi ?", "SUBMITTED", false),
				message("C2", "totox", "corrigé\n\n"+mark, "SUBMITTED", true),
				// The same mark copied by someone else, then a message typed by hand with the account of Newton.
				message("C3", "bot", "corrigé\n\n"+mark, "SUBMITTED", false),
				message("C4", "totox", "à la main", "SUBMITTED", true))),
		"api-graphql.2.out": page("",
			thread("T2", `"isResolved":true,"path":"b.go","line":null,"originalLine":9`, 1, message("C5", "", "vu", "SUBMITTED", false)),
			// A review being written: its drafts are not there yet, except a reply Newton posted into it.
			thread("T3", `"isResolved":false,"path":"c.go","line":1,"originalLine":1`, 1, message("C6", "ana", "brouillon", "PENDING", false)),
			thread("T4", `"isResolved":false,"path":"d.go","line":null,"originalLine":null`, 3,
				message("C7", "ana", "question", "SUBMITTED", false),
				message("C8", "totox", "réponse\n\n"+forge.ReplyMark("C7"), "PENDING", true),
				message("C9", "totox", "mon brouillon", "PENDING", true))),
	})
	got, err := g.Threads(bg, t.TempDir(), pr7)
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.Thread{
		{ID: "T1", Path: "a.go", Line: 3, Omitted: 99, Messages: []forge.Message{
			{ID: "C1", Author: "ana", Text: "pourquoi ?"},
			{ID: "C2", Author: "totox", Text: "corrigé", Answers: "C1"},
			{ID: "C3", Author: "bot", Text: "corrigé\n\n" + mark},
			{ID: "C4", Author: "totox", Text: "à la main"},
		}},
		{ID: "T2", Resolved: true, Path: "b.go", Line: 9, Messages: []forge.Message{{ID: "C5", Author: "ghost", Text: "vu"}}},
		{ID: "T4", Path: "d.go", Messages: []forge.Message{
			{ID: "C7", Author: "ana", Text: "question"},
			{ID: "C8", Author: "totox", Text: "réponse", Answers: "C7"},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	cs := calls(t, rec)
	if len(cs) != 3 {
		t.Fatalf("%+v", cs)
	}
	first, second := variables(cs[1]), variables(cs[2])
	if _, ok := first["after"]; ok || first["id"] != "PR_1" || second["after"] != "cur1" {
		t.Fatalf("%v %v", first, second)
	}
}

func TestThreadsErrors(t *testing.T) {
	for name, answers := range map[string]map[string]string{
		"exit code":  {"api-graphql.code": "1", "api-graphql.err": "boom"},
		"errors":     {"api-graphql.out": `{"data":null,"errors":[{"message":"boom"}]}`},
		"unreadable": {"api-graphql.out": `boom`},
		"no node":    {"api-graphql.out": `{"data":{"node":null}}`},
	} {
		answers["pr-view.out"] = `{"id":"PR_1"}`
		g, _ := gh(t, answers)
		if got, err := g.Threads(bg, t.TempDir(), pr7); err == nil {
			t.Errorf("%s : %+v", name, got)
		}
	}
}

func TestReplyPostsInTheThread(t *testing.T) {
	g, rec := gh(t, map[string]string{"api-graphql.out": `{"data":{"addPullRequestReviewThreadReply":{"comment":{"id":"C"}}}}`})
	// A body starting with « @ » must be sent as it is, not read as a file name.
	if err := g.Reply(bg, t.TempDir(), "T1", "@ana corrigé"); err != nil {
		t.Fatal(err)
	}
	cs := calls(t, rec)
	v := variables(cs[0])
	if len(cs) != 1 || v["thread"] != "T1" || v["body"] != "@ana corrigé" || !strings.Contains(v["query"], "addPullRequestReviewThreadReply") {
		t.Fatalf("%+v", cs)
	}
	// Newton resolves no thread.
	if strings.Contains(v["query"], "resolveReviewThread") {
		t.Fatal(v["query"])
	}
	g, _ = gh(t, map[string]string{"api-graphql.out": `{"errors":[{"message":"thread gone"}]}`})
	if err := g.Reply(bg, t.TempDir(), "T1", "x"); err == nil || !strings.Contains(err.Error(), "thread gone") {
		t.Fatal(err)
	}
}

func TestLocalForgeHasNoDiscussion(t *testing.T) {
	l := forge.Local{}
	refusal, err := l.AutoMerge(bg, "", forge.PR{}, "squash", "t")
	if err != nil || refusal != "" {
		t.Fatal(refusal, err)
	}
	if ts, err := l.Threads(bg, "", forge.PR{}); err != nil || ts != nil {
		t.Fatal(ts, err)
	}
	if err := l.Reply(bg, "", "T", "b"); err != nil {
		t.Fatal(err)
	}
}

func review(id, author, state, body, at string) string {
	date := "null" // as GitHub gives it for a draft
	if at != "" {
		date = fmt.Sprintf("%q", at)
	}
	return fmt.Sprintf(`{"id":%q,"author":{"login":%q},"state":%q,"body":%q,"submittedAt":%s}`, id, author, state, body, date)
}

func comment(id, author, body string, mine bool) string {
	return commentAt(id, author, body, mine, at(9))
}

func commentAt(id, author, body string, mine bool, at string) string {
	return fmt.Sprintf(`{"id":%q,"author":{"login":%q},"body":%q,"viewerDidAuthor":%t,"createdAt":%q}`, id, author, body, mine, at)
}

// general is a general comment as Reviews returns it.
func general(id, author, text string, hour int, resolved bool) forge.Thread {
	return forge.Thread{ID: id, Resolved: resolved, CommentedAt: time.Date(2026, 12, 27, hour, 0, 0, 0, time.UTC),
		Messages: []forge.Message{{ID: id, Author: author, Text: text}}}
}

func discussion(comments []string, reviews ...string) map[string]string {
	return map[string]string{"pr-view.out": fmt.Sprintf(`{"reviews":[%s],"comments":[%s]}`,
		strings.Join(reviews, ","), strings.Join(comments, ","))}
}

func at(hour int) string { return fmt.Sprintf("2026-12-27T%02d:00:00Z", hour) }

func TestReviewsKeepsTheSummariesToHandle(t *testing.T) {
	summary := func(id, author string, hour int, resolved bool) forge.Thread {
		return forge.Thread{ID: id, Resolved: resolved, ReviewedAt: time.Date(2026, 12, 27, hour, 0, 0, 0, time.UTC),
			Messages: []forge.Message{{ID: id, Author: author, Text: "à revoir"}}}
	}
	for name, c := range map[string]struct {
		reviews []string
		want    []forge.Thread
	}{
		"commented":         {[]string{review("R1", "claude", "COMMENTED", "à revoir", at(9))}, []forge.Thread{summary("R1", "claude", 9, false)}},
		"changes requested": {[]string{review("R1", "ana", "CHANGES_REQUESTED", "à revoir", at(9))}, []forge.Thread{summary("R1", "ana", 9, false)}},
		"approved":          {[]string{review("R1", "ana", "APPROVED", "à revoir", at(9))}, nil},
		"pending":           {[]string{review("R1", "ana", "PENDING", "à revoir", "")}, nil},
		"no text":           {[]string{review("R1", "ana", "COMMENTED", "", at(9)), review("R2", "ana", "CHANGES_REQUESTED", " \r\n\t ", at(9))}, nil},
		"dismissed":         {[]string{review("R1", "ana", "DISMISSED", "à revoir", at(9))}, []forge.Thread{summary("R1", "ana", 9, true)}},
		"approved afterwards": {[]string{review("R1", "ana", "COMMENTED", "à revoir", at(9)), review("R2", "ana", "APPROVED", "", at(10))},
			[]forge.Thread{summary("R1", "ana", 9, true)}},
		"approved before": {[]string{review("R1", "ana", "APPROVED", "", at(8)), review("R2", "ana", "COMMENTED", "à revoir", at(9))},
			[]forge.Thread{summary("R2", "ana", 9, false)}},
		"approved by someone else": {[]string{review("R1", "ana", "COMMENTED", "à revoir", at(9)), review("R2", "bob", "APPROVED", "", at(10))},
			[]forge.Thread{summary("R1", "ana", 9, false)}},
		// Two deleted accounts are not the same person.
		"no author": {[]string{review("R1", "", "COMMENTED", "à revoir", at(9)), review("R2", "", "APPROVED", "", at(10))},
			[]forge.Thread{summary("R1", "ghost", 9, false)}},
	} {
		g, rec := gh(t, discussion(nil, c.reviews...))
		got, err := g.Reviews(bg, t.TempDir(), pr7)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s : %+v %v", name, got, err)
		}
		if cs := calls(t, rec); len(cs) != 1 || !has(cs[0].Args, "pr", "view", "7", "--json", "reviews,comments") {
			t.Errorf("%s : %+v", name, cs)
		}
	}
}

func TestReviewsRecognizesTheAnswerOfNewton(t *testing.T) {
	mark := forge.ReplyMark("R1")
	g, _ := gh(t, discussion([]string{
		comment("IC1", "bob", "un commentaire ordinaire", false),
		comment("IC2", "tiers", "copie\n\n"+mark, false),
		comment("IC3", "totox", "à la main", true),
		comment("IC4", "totox", "corrigé\n\n"+forge.ReplyMark("R2"), true),
	}, review("R1", "ana", "COMMENTED", "un", at(9)), review("R2", "ana", "COMMENTED", "deux", at(10))))
	got, err := g.Reviews(bg, t.TempDir(), pr7)
	if err != nil || len(got) != 5 {
		t.Fatalf("%+v %v", got, err)
	}
	// The other comments are ordinary ones, the mark copied by someone else included; IC4 is the answer to R2.
	comments := []forge.Thread{general("IC1", "bob", "un commentaire ordinaire", 9, false),
		general("IC2", "tiers", "copie\n\n"+mark, 9, false), general("IC3", "totox", "à la main", 9, false)}
	if !reflect.DeepEqual(got[2:], comments) {
		t.Fatalf("%+v", got[2:])
	}
	if want := []forge.Message{{ID: "R1", Author: "ana", Text: "un"}}; !reflect.DeepEqual(got[0].Messages, want) {
		t.Fatalf("%+v", got[0].Messages)
	}
	want := []forge.Message{{ID: "R2", Author: "ana", Text: "deux"}, {ID: "IC4", Author: "totox", Text: "corrigé", Answers: "R2"}}
	if !reflect.DeepEqual(got[1].Messages, want) {
		t.Fatalf("%+v", got[1].Messages)
	}
}

// The remark of a robot written outside any review, as on the pull request of the bug.
func TestReviewsKeepsTheGeneralComments(t *testing.T) {
	const text = "**Minor** : test en double"
	one := func(author string, resolved bool) []forge.Thread {
		return []forge.Thread{general("IC1", author, text, 9, resolved)}
	}
	for name, c := range map[string]struct {
		comments []string
		reviews  []string
		want     []forge.Thread
	}{
		"robot":                       {[]string{comment("IC1", "claude", text, false)}, nil, one("claude", false)},
		"person":                      {[]string{comment("IC1", "ana", text, false)}, nil, one("ana", false)},
		"account of Newton":           {[]string{comment("IC1", "totox", text, true)}, nil, one("totox", false)},
		"deleted account":             {[]string{comment("IC1", "", text, false)}, nil, one("ghost", false)},
		"github-actions":              {[]string{comment("IC1", "github-actions", text, false)}, nil, nil},
		"empty":                       {[]string{comment("IC1", "ana", "", false), comment("IC2", "ana", " \r\n\t ", false)}, nil, nil},
		"answer of a gone target":     {[]string{comment("IC1", "totox", "fait\n\n"+forge.ReplyMark("IC0"), true)}, nil, nil},
		"approved afterwards":         {[]string{comment("IC1", "ana", text, false)}, []string{review("R1", "ana", "APPROVED", "", at(10))}, one("ana", true)},
		"approved before":             {[]string{comment("IC1", "ana", text, false)}, []string{review("R1", "ana", "APPROVED", "", at(8))}, one("ana", false)},
		"approved by someone else":    {[]string{comment("IC1", "ana", text, false)}, []string{review("R1", "bob", "APPROVED", "", at(10))}, one("ana", false)},
		"approval of no known author": {[]string{comment("IC1", "", text, false)}, []string{review("R1", "", "APPROVED", "", at(10))}, one("ghost", false)},
	} {
		g, _ := gh(t, discussion(c.comments, c.reviews...))
		got, err := g.Reviews(bg, t.TempDir(), pr7)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s : %+v %v", name, got, err)
		}
	}
}

func TestReviewsEndsAnAnsweredComment(t *testing.T) {
	g, _ := gh(t, discussion([]string{
		comment("IC1", "claude", "à revoir", false),
		comment("IC2", "totox", "corrigé\n\n"+forge.ReplyMark("IC1"), true),
	}))
	got, err := g.Reviews(bg, t.TempDir(), pr7)
	want := general("IC1", "claude", "à revoir", 9, false)
	want.Messages = append(want.Messages, forge.Message{ID: "IC2", Author: "totox", Text: "corrigé", Answers: "IC1"})
	if err != nil || !reflect.DeepEqual(got, []forge.Thread{want}) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestReviewsErrors(t *testing.T) {
	for name, answers := range map[string]map[string]string{
		"exit code":  {"pr-view.code": "1", "pr-view.err": "boom"},
		"unreadable": {"pr-view.out": "boom"},
	} {
		g, _ := gh(t, answers)
		if got, err := g.Reviews(bg, t.TempDir(), pr7); err == nil {
			t.Errorf("%s : %+v", name, got)
		}
	}
}

func TestCommentPostsOnThePullRequest(t *testing.T) {
	g, rec := gh(t, map[string]string{"pr-comment.out": "https://github.com/a/b/pull/7#issuecomment-1\n"})
	// A body starting with « @ » must be sent as it is, not read as a file name.
	if err := g.Comment(bg, t.TempDir(), pr7, "@ana corrigé\nsur deux lignes"); err != nil {
		t.Fatal(err)
	}
	cs := calls(t, rec)
	if len(cs) != 1 || !has(cs[0].Args, "pr", "comment", "7", "--body-file", "-") || cs[0].Stdin != "@ana corrigé\nsur deux lignes" {
		t.Fatalf("%+v", cs)
	}
	g, _ = gh(t, map[string]string{"pr-comment.code": "1", "pr-comment.err": "locked"})
	if err := g.Comment(bg, t.TempDir(), pr7, "x"); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatal(err)
	}
}

func TestLocalForgeHasNoReview(t *testing.T) {
	l := forge.Local{}
	if ts, err := l.Reviews(bg, "", forge.PR{}); err != nil || ts != nil {
		t.Fatal(ts, err)
	}
	if err := l.Comment(bg, "", forge.PR{}, "b"); err != nil {
		t.Fatal(err)
	}
}
