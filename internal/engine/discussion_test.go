package engine_test

// Discussion threads of a pull request send the ticket back to the Developer.

import (
	"errors"
	"strings"
	"testing"

	"newton/internal/forge"
	"newton/internal/store"
)

// thread is an unresolved thread on a.go, one message per author.
func thread(id string, line int, authors ...string) forge.Thread {
	th := forge.Thread{ID: id, Path: "a.go", Line: line}
	for i, a := range authors {
		th.Messages = append(th.Messages, forge.Message{ID: id + "-" + string(rune('a'+i)), Author: a, Text: "remarque de " + a})
	}
	return th
}

func TestThreadsSendBackToDeveloper(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	b.ff.setThreads(thread("T1", 42, "lea-m"), thread("T2", 97, "copilot"))
	tk := b.toCI(t, "Filtre")
	b.poll()
	if len(b.f.callsOf("developpeur")) != 2 || len(b.f.callsOf("relecteur")) != 2 || len(b.f.callsOf("testeur")) != 1 {
		t.Fatalf("%d développeurs, %d relecteurs, %d testeurs", len(b.f.callsOf("developpeur")),
			len(b.f.callsOf("relecteur")), len(b.f.callsOf("testeur")))
	}
	if rev := b.f.callsOf("relecteur")[1].Prompt; !strings.Contains(rev, "git diff h1..HEAD") {
		t.Fatal("the Reviewer does not review the fix alone")
	}
	got := b.reloadPR(t, tk.ID)
	list := got.Threads.List()
	if got.Step != "integration" || got.State != "ci" || got.Cause != store.CauseDiscussion || len(list) != 2 ||
		list[0].ID != "T1" || list[0].LastID != "T1-a" || list[0].Where != "a.go:42" || b.ff.count("AutoMerge 1") != 2 {
		t.Fatalf("%+v %v", got, b.ff.calls)
	}
	expect(t, b.returns(t, tk.ID), store.ReturnDiscussion)
	events := eventsOf(t, b.s, store.EventRetourDiscussion)
	want := "2 fils de la PR #1 transmis au Développeur : a.go:42 (lea-m), a.go:97 (copilot)."
	if len(events) != 1 || events[0].TicketID != tk.ID || events[0].Message != want {
		t.Fatalf("%+v", events)
	}
}

func TestThreadsThatDoNotSendBack(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	resolved := thread("T1", 1, "lea-m")
	resolved.Resolved = true
	answered := thread("T2", 2, "lea-m", "moi")
	answered.Messages[1].Answers = "T2-a"
	b := newBench(t)
	b.ff.set(open("pass"))
	b.ff.setThreads(resolved, answered)
	tk := b.toCI(t, "Filtre")
	b.poll()
	if got := b.reloadPR(t, tk.ID); got.State != "ci" || got.PRReady != "verte" || len(b.f.callsOf("developpeur")) != 1 {
		t.Fatalf("%+v", got)
	}
	// Someone writes after the reply, with or without the account of Newton: it has no mark.
	again := answered
	again.Messages = append(again.Messages, forge.Message{ID: "T2-c", Author: "moi", Text: "toujours faux"})
	b.ff.setThreads(resolved, again)
	b.poll()
	if list := b.reloadPR(t, tk.ID).Threads.List(); len(b.f.callsOf("developpeur")) != 2 || len(list) != 1 ||
		list[0].LastID != "T2-c" || len(list[0].Messages) != 3 {
		t.Fatalf("%+v", list)
	}
}

func TestThreadsWaitForTheChecks(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pending"))
	b.ff.setThreads(thread("T1", 1, "lea-m"))
	tk := b.toCI(t, "Filtre")
	b.poll()
	if b.ff.count("Threads") != 0 || len(b.f.callsOf("developpeur")) != 1 {
		t.Fatalf("%v", b.ff.calls)
	}
	b.ff.set(open("pass"))
	b.poll()
	expect(t, b.returns(t, tk.ID), store.ReturnDiscussion)
}

func TestRedCIAndThreadsMakeOneReturn(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	for name, rerunOK := range map[string]bool{"rerun refused": false, "still red after the rerun": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.ff.rerunOK = rerunOK
			b.ff.logs = "JOURNAL-CI"
			b.ff.set(ciAt(rerunSHA, "fail", 1), ciAt(rerunSHA, "fail", 2), ciAt("h2", "pending", 3))
			b.ff.setThreads(thread("T1", 42, "lea-m"))
			tk := b.toCI(t, "Filtre")
			b.poll()
			if rerunOK {
				// The one rerun comes first.
				if len(b.f.callsOf("developpeur")) != 1 {
					t.Fatal("sent back before the rerun")
				}
				b.poll()
			}
			got := b.reloadPR(t, tk.ID)
			dev := b.f.callsOf("developpeur")
			if len(dev) != 2 || !strings.Contains(dev[1].Prompt, "JOURNAL-CI") || len(got.Threads.List()) != 1 {
				t.Fatalf("%d développeurs, %+v", len(dev), got)
			}
			expect(t, b.returns(t, tk.ID), store.ReturnDiscussion)
			want := "1 fil de la PR #1 transmis au Développeur : a.go:42 (lea-m). CI en échec transmise en même temps : test."
			if events := eventsOf(t, b.s, store.EventRetourDiscussion); len(events) != 1 || events[0].Message != want {
				t.Fatalf("%+v", events)
			}
		})
	}
}

func TestThreadsNotReadWhenTheyCannotCount(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	for name, c := range map[string]struct {
		status forge.Status
		local  bool
	}{
		"conflict":     {status: forge.Status{State: "OPEN", Mergeable: "CONFLICTING"}},
		"merged":       {status: forge.Status{State: "MERGED"}},
		"closed":       {status: forge.Status{State: "CLOSED"}},
		"local remote": {status: open("pass"), local: true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.local = c.local
			b.ff.set(c.status, open("pending"))
			b.ff.setThreads(thread("T1", 1, "lea-m"))
			b.toCI(t, "Filtre")
			b.poll()
			if b.ff.count("Threads") != 0 || len(eventsOf(t, b.s, store.EventRetourDiscussion)) != 0 {
				t.Fatalf("%v", b.ff.calls)
			}
		})
	}
}

func TestUnreadableThreadsStop(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	b.ff.threadsErr = errors.New("réseau coupé")
	tk := b.toCI(t, "Filtre")
	for range 9 {
		b.poll()
	}
	if got := b.reloadPR(t, tk.ID); got.State != "ci" || got.PRReady != "" || got.Retries != 0 {
		t.Fatalf("%+v", got)
	}
	for range 30 {
		b.poll()
		if got := b.reloadPR(t, tk.ID); got.State == "failed" {
			if !strings.Contains(got.Error, "réseau coupé") {
				t.Fatal(got.Error)
			}
			return
		}
	}
	t.Fatal("never stopped")
}

// A robot that writes again after each pass turns without end: only the user stops the ticket.
func TestThreadsAgainAndAgain(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	b.ff.setThreads(thread("T1", 88, "copilot"))
	tk := b.toCI(t, "Filtre")
	for range 4 {
		b.poll()
	}
	got := b.reloadPR(t, tk.ID)
	if got.State != "ci" || got.Error != "" || len(b.f.callsOf("developpeur")) != 5 ||
		len(eventsOf(t, b.s, store.EventRetourDiscussion)) != 4 {
		t.Fatalf("%+v", got)
	}
	d := store.ReturnDiscussion
	expect(t, b.returns(t, tk.ID), d, d, d, d)
}
