package workflow_test

import (
	"reflect"
	"testing"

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
