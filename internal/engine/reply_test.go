package engine_test

// Once the fix is pushed, Newton replies in each thread given to the Developer.

import (
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"newton/internal/forge"
	"newton/internal/store"
)

// calledAfter gives the calls of the fake platform whose name starts with one of the prefixes, in order.
func (f *fakeForge) calledAfter(prefixes ...string) (out []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(c, p) }) {
			out = append(out, strings.Fields(c)[0])
		}
	}
	return out
}

func (b *bench) remoteHead(t *testing.T, branch string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", filepath.Join(b.data, "repos", "boutique"), "ls-remote", "origin", "refs/heads/"+branch).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestRepliesArePostedAfterThePush(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	b.ff.setThreads(thread("T1", 1, "lea-m"), thread("T2", 2, "copilot"))
	tk := b.toCIWith(t, "Filtre", replies("fait", 2))
	before := b.remoteHead(t, tk.Branch)
	b.poll()
	if b.remoteHead(t, tk.Branch) == before {
		t.Fatal("the fix is not pushed")
	}
	want := []string{"OpenPR", "AutoMerge", "Threads", "OpenPR", "Threads", "Reply", "Reply", "AutoMerge"}
	if got := b.ff.calledAfter("OpenPR", "AutoMerge", "Threads", "Reply"); !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
	if want := []string{"fait 1\n\n<!-- newton:T1-a -->", "fait 2\n\n<!-- newton:T2-a -->"}; !slices.Equal(b.ff.replies, want) {
		t.Fatalf("%q", b.ff.replies)
	}
	got := b.reloadPR(t, tk.ID)
	if list := got.Threads.List(); got.State != "ci" || len(list) != 2 || !list[0].Answered || !list[1].Answered {
		t.Fatalf("%+v", got)
	}
	// The replies close the matter: the ticket waits for the merge.
	b.poll()
	if got := b.reloadPR(t, tk.ID); got.PRReady != "verte" || len(b.f.callsOf("developpeur")) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestRepliesWithoutNewCommit(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	b.ff.setThreads(thread("T1", 1, "lea-m"))
	tk := b.toCIWith(t, "Filtre", replies("rien à changer", 1))
	before := b.remoteHead(t, tk.Branch)
	b.f.do("developpeur", func(string) {})
	b.poll()
	if got := b.reloadPR(t, tk.ID); got.State != "ci" || b.remoteHead(t, tk.Branch) != before || len(b.ff.replies) != 1 {
		t.Fatalf("%+v %q", got, b.ff.replies)
	}
}

func TestNoReplyBeforeTheReviewedFixIsPushed(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	b.ff.setThreads(thread("T1", 1, "lea-m"))
	tk := b.toCI(t, "Filtre")
	b.f.set("developpeur", out(replies("PREMIERE", 1)), out(replies("SECONDE", 1)))
	b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	var early int
	b.f.do("relecteur", func(string) { early += b.ff.count("Reply") })
	b.poll()
	if early != 0 || len(b.ff.replies) != 1 || !strings.HasPrefix(b.ff.replies[0], "SECONDE 1") {
		t.Fatalf("%d %q %+v", early, b.ff.replies, b.reloadPR(t, tk.ID))
	}
}

func TestFailedReplyIsRetriedWithoutDoubling(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	b.ff.setThreads(thread("T1", 1, "lea-m"), thread("T2", 2, "lea-m"))
	b.ff.replyErr = map[string]error{"T2": errors.New("gh api graphql : réseau coupé")}
	tk := b.toCIWith(t, "Filtre", replies("fait", 2))
	b.poll()
	// The first failure was retried at once, without posting on T1 again; the second one stops the ticket.
	got := b.reloadPR(t, tk.ID)
	if got.State != "failed" || got.Step != "integration" || !strings.Contains(got.Error, "réseau coupé") ||
		b.ff.count("Reply T1") != 1 || b.ff.count("Reply T2") != 2 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
	// « Relancer » finishes the job.
	b.ff.replyErr = nil
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	got = b.reloadPR(t, tk.ID)
	list := got.Threads.List()
	if got.State != "ci" || len(b.ff.replies) != 2 || b.ff.count("Reply T1") != 1 || !list[0].Answered || !list[1].Answered {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

// A thread deleted on GitHub cannot be answered: it must not block the ticket.
func TestDeletedThreadIsSkipped(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	b.ff.setThreads(thread("T1", 1, "lea-m"), thread("T2", 2, "lea-m"))
	tk := b.toCIWith(t, "Filtre", replies("fait", 2))
	b.f.do("developpeur", func(dir string) {
		b.ff.setThreads(thread("T2", 2, "lea-m"))
		commitFile(t, dir, "correctif.txt", "x\n")
	})
	b.poll()
	if got := b.reloadPR(t, tk.ID); got.State != "ci" || b.ff.count("Reply T1") != 0 || b.ff.count("Reply T2") != 1 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
}

func TestNewMessageAfterTheReplySendsTheWholeThreadBack(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	b.ff.setThreads(thread("T1", 1, "lea-m"))
	tk := b.toCIWith(t, "Filtre", replies("fait", 1))
	b.poll()
	b.ff.mu.Lock()
	b.ff.threads[0].Messages = append(b.ff.threads[0].Messages, forge.Message{ID: "T1-new", Author: "lea-m", Text: "encore"})
	b.ff.mu.Unlock()
	b.poll()
	dev := b.f.callsOf("developpeur")
	if len(dev) != 3 || !strings.Contains(dev[2].Prompt, "> remarque de lea-m") || !strings.Contains(dev[2].Prompt, "> fait 1") ||
		!strings.Contains(dev[2].Prompt, "> encore") {
		t.Fatalf("%d développeurs", len(dev))
	}
	d := store.ReturnDiscussion
	expect(t, b.returns(t, tk.ID), d, d)
}
