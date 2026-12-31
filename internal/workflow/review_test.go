package workflow_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"newton/internal/forge"
	"newton/internal/store"
	"newton/internal/workflow"
)

func msg(id, author, text, answers string) forge.Message {
	return forge.Message{ID: id, Author: author, Text: text, Answers: answers}
}

func TestToAnswer(t *testing.T) {
	human := msg("1", "ana", "pourquoi ?", "")
	reply := msg("2", "totox", "corrigé", "1")
	for _, c := range []struct {
		name   string
		thread forge.Thread
		want   bool
	}{
		{"a human", forge.Thread{Messages: []forge.Message{human}}, true},
		{"a robot", forge.Thread{Messages: []forge.Message{msg("1", "copilot", "x", "")}}, true},
		{"resolved", forge.Thread{Resolved: true, Messages: []forge.Message{human}}, false},
		{"Newton replied last", forge.Thread{Messages: []forge.Message{human, reply}}, false},
		{"written after the reply", forge.Thread{Messages: []forge.Message{human, reply, msg("3", "ana", "non", "")}}, true},
		// Typed by hand with the account Newton uses: no mark, so a new message.
		{"typed with Newton's account", forge.Thread{Messages: []forge.Message{human, reply, msg("3", "totox", "en fait", "")}}, true},
		{"no message", forge.Thread{}, false},
	} {
		if got := len(workflow.ToAnswer([]forge.Thread{c.thread})) == 1; got != c.want {
			t.Errorf("%s : %v", c.name, got)
		}
	}
}

func discussed() []forge.Thread {
	return []forge.Thread{
		{ID: "T1", Path: "a.go", Line: 3, Omitted: 2, Messages: []forge.Message{
			msg("1", "ana", "pourquoi ?", ""), msg("2", "totox", "corrigé", "1"), msg("3", "ana", "non", "")}},
		{ID: "T2", Path: "b.go", Messages: []forge.Message{msg("4", "bot", "attention", "")}},
	}
}

func wantThreads() []store.ReviewThread {
	return []store.ReviewThread{
		{ID: "T1", LastID: "3", Where: "a.go:3", Omitted: 2, Messages: []store.ReviewMessage{
			{Author: "ana", Text: "pourquoi ?"}, {Author: "totox", Text: "corrigé"}, {Author: "ana", Text: "non"}}},
		{ID: "T2", LastID: "4", Where: "b.go", Messages: []store.ReviewMessage{{Author: "bot", Text: "attention"}}},
	}
}

// The same threads, again and again, send the ticket back whole and never stop it.
func TestDiscuss(t *testing.T) {
	x := integ()
	x.CIRerunChecks = store.NewCIRerunChecks([]store.CIRerunCheck{{Name: "test", Link: "l"}})
	for i := 1; i <= 4; i++ {
		x = workflow.Discuss(x, discussed(), "", "sha")
		if x.Step != "developpement" || x.Agent != "developpeur" || x.State != "idle" || x.Error != "" || !x.CIFix ||
			x.FixBase != "sha" || x.Cause != store.CauseDiscussion || x.Feedback != "" || x.CIRerunChecks != "" {
			t.Fatalf("%d : %+v", i, x)
		}
		if got := x.Threads.List(); !reflect.DeepEqual(got, wantThreads()) {
			t.Fatalf("%d : %+v", i, got)
		}
		x.Step, x.State, x.Agent = "integration", "ci", ""
	}
}

// A red CI and threads read together make a single return carrying both.
func TestDiscussWithARedCI(t *testing.T) {
	x := workflow.Discuss(integ(), discussed(), "JOURNAL", "sha")
	if x.Agent != "developpeur" || x.Cause != store.CauseDiscussion || x.FeedbackFrom != "ci" || x.Feedback != "JOURNAL" ||
		!reflect.DeepEqual(x.Threads.List(), wantThreads()) {
		t.Fatalf("%+v", x)
	}
}

func TestDiscussReplacesTheThreads(t *testing.T) {
	x := workflow.Discuss(integ(), discussed(), "", "sha")
	x = workflow.Discuss(x, discussed()[1:], "", "sha")
	if got := x.Threads.List(); !reflect.DeepEqual(got, wantThreads()[1:]) {
		t.Fatalf("%+v", got)
	}
}

// The fix of a discussion follows the way of a CI fix: reviewed alone, then back to integration.
func TestDiscussionFixGoesBackToIntegration(t *testing.T) {
	x := workflow.Done(workflow.Discuss(integ(), discussed(), "", "sha"), done(""), false)
	if x.Agent != "relecteur" {
		t.Fatalf("%+v", x)
	}
	back := workflow.Done(x, done("retour"), false)
	if back.Agent != "developpeur" || back.Cause != store.CauseDiscussion || back.Threads != x.Threads {
		t.Fatalf("%+v", back)
	}
	ok := workflow.Done(x, done("ok"), false)
	if ok.Step != "integration" || ok.State != "idle" || ok.CIFix || ok.Threads != x.Threads {
		t.Fatalf("%+v", ok)
	}
}

func TestRetryKeepsThreadsAndClosedOutsideForgetsThePR(t *testing.T) {
	x := integ()
	x.State, x.AutoMergeRefusal, x.PRReady = "failed", "refusé", "verte"
	x.Threads = store.NewReviewThreads(wantThreads())
	y, err := workflow.Retry(x)
	if err != nil || y.Threads != x.Threads {
		t.Fatalf("%+v %v", y, err)
	}
	z := workflow.ClosedOutside(x)
	if z.Threads != "" || z.AutoMergeRefusal != "" || z.PRReady != "" {
		t.Fatalf("%+v", z)
	}
}

func TestTakeReplies(t *testing.T) {
	ticket := store.Ticket{Threads: store.NewReviewThreads([]store.ReviewThread{{ID: "T1"}, {ID: "T2"}})}
	got, err := workflow.TakeReplies(ticket, []workflow.Reply{{Thread: 2, Text: " deux "}, {Thread: 1, Text: "un"}})
	if list := got.List(); err != nil || len(list) != 2 || list[0].Reply != "un" || list[1].Reply != "deux" {
		t.Fatalf("%+v %v", list, err)
	}
	for name, replies := range map[string][]workflow.Reply{
		"missing": {{Thread: 1, Text: "un"}},
		"empty":   {{Thread: 1, Text: "un"}, {Thread: 2, Text: "  "}},
		"unknown": {{Thread: 1, Text: "un"}, {Thread: 2, Text: "deux"}, {Thread: 0, Text: "zéro"}},
	} {
		if _, err := workflow.TakeReplies(ticket, replies); !errors.Is(err, workflow.ErrBadOutcome) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Threads already answered expect nothing more: what an agent returns then is ignored.
	done := store.Ticket{Threads: store.NewReviewThreads([]store.ReviewThread{{ID: "T1", Reply: "un", Answered: true}})}
	if got, err := workflow.TakeReplies(done, []workflow.Reply{{Thread: 7, Text: "x"}}); err != nil || got != done.Threads {
		t.Fatalf("%+v %v", got, err)
	}
}

func summary(id string, messages ...forge.Message) forge.Thread {
	paris := time.FixedZone("CET", 3600)
	return forge.Thread{ID: id, ReviewedAt: time.Date(2026, 12, 27, 10, 6, 46, 0, paris),
		Messages: append([]forge.Message{msg(id, "claude", "1 point Minor", "")}, messages...)}
}

func TestDiscussCarriesTheSummaries(t *testing.T) {
	x := workflow.Discuss(integ(), []forge.Thread{discussed()[1], summary("R1")}, "", "sha")
	want := []store.ReviewThread{wantThreads()[1], {ID: "R1", LastID: "R1", Review: true,
		Where:    "synthèse de la revue du 27/12/2026 à 09:06 UTC",
		Messages: []store.ReviewMessage{{Author: "claude", Text: "1 point Minor"}}}}
	if got := x.Threads.List(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if _, err := workflow.TakeReplies(x, []workflow.Reply{{Thread: 1, Text: "un"}}); !errors.Is(err, workflow.ErrBadOutcome) {
		t.Fatal("a summary without any reply is accepted:", err)
	}
}

func TestToAnswerWithSummaries(t *testing.T) {
	resolved := summary("R2")
	resolved.Resolved = true
	got := workflow.ToAnswer([]forge.Thread{summary("R1"), resolved, summary("R3", msg("IC1", "totox", "corrigé", "R3"))})
	if len(got) != 1 || got[0].ID != "R1" {
		t.Fatalf("%+v", got)
	}
}

func general(id string, messages ...forge.Message) forge.Thread {
	paris := time.FixedZone("CET", 3600)
	return forge.Thread{ID: id, CommentedAt: time.Date(2026, 12, 31, 14, 13, 2, 0, paris),
		Messages: append([]forge.Message{msg(id, "claude", "Minor : test en double", "")}, messages...)}
}

func TestDiscussCarriesTheGeneralComments(t *testing.T) {
	x := workflow.Discuss(integ(), []forge.Thread{discussed()[1], summary("R1"), general("IC1")}, "", "sha")
	want := []store.ReviewThread{wantThreads()[1],
		{ID: "R1", LastID: "R1", Review: true, Where: "synthèse de la revue du 27/12/2026 à 09:06 UTC",
			Messages: []store.ReviewMessage{{Author: "claude", Text: "1 point Minor"}}},
		{ID: "IC1", LastID: "IC1", Comment: true, Where: "commentaire général du 31/12/2026 à 13:13 UTC",
			Messages: []store.ReviewMessage{{Author: "claude", Text: "Minor : test en double"}}}}
	if got := x.Threads.List(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	_, err := workflow.TakeReplies(x, []workflow.Reply{{Thread: 1, Text: "un"}, {Thread: 2, Text: "deux"}})
	if !errors.Is(err, workflow.ErrBadOutcome) {
		t.Fatal("a comment without any reply is accepted:", err)
	}
}

func TestToAnswerWithGeneralComments(t *testing.T) {
	resolved := general("IC2")
	resolved.Resolved = true
	got := workflow.ToAnswer([]forge.Thread{general("IC1"), resolved, general("IC3", msg("IC4", "totox", "corrigé", "IC3"))})
	if len(got) != 1 || got[0].ID != "IC1" {
		t.Fatalf("%+v", got)
	}
}
