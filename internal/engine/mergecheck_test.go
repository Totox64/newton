package engine_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
)

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	out, err := c.Output()
	if err != nil {
		t.Errorf("%v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// pass makes one scheduling pass and waits for what it started.
func (b *bench) pass() int {
	n := b.e.Tick(context.Background())
	b.e.Wait()
	return n
}

// until makes scheduling passes until the ticket waits for agent, before anything checks or launches it.
func (b *bench) until(t *testing.T, id int64, agent string) store.Ticket {
	t.Helper()
	for range 50 {
		b.pass()
		if got, _ := b.s.Ticket(id); got.Agent == agent && got.State == "idle" {
			return got
		}
	}
	t.Fatal("le ticket n'attend jamais", agent)
	return store.Ticket{}
}

// waitingFor is a ticket of an autonomous project, waiting for agent, whose Developer committed code.txt.
func waitingFor(t *testing.T, agent string) (*bench, store.Ticket, string) {
	t.Helper()
	gitIdentity(t)
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.ff.set(open("pending"))
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "code.txt", "branche\n") })
	tk := b.ticket(t, "feature", "Filtre")
	got := b.until(t, tk.ID, agent)
	return b, got, engine.WorktreeDir(b.data, "boutique", tk.ID)
}

func (b *bench) returns(t *testing.T, id int64) (origins []string) {
	t.Helper()
	rs, err := b.s.Returns(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		origins = append(origins, r.Origin)
	}
	return origins
}

func TestMergeCheckWithoutConflictChangesNothing(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, tk, _ := waitingFor(t, "relecteur")
	b.seed(t, "autre.txt", "x\n")
	b.drain()
	for agent, want := range map[string]int{"developpeur": 1, "relecteur": 1, "testeur": 1} {
		if got := len(b.f.callsOf(agent)); got != want {
			t.Errorf("%s : %d exécutions, %d attendues", agent, got, want)
		}
	}
	if got := b.returns(t, tk.ID); len(got) != 0 {
		t.Error(got)
	}
	for _, agent := range []string{"relecteur", "testeur"} {
		if p := b.f.callsOf(agent)[0].Prompt; strings.Contains(p, earlyTitle) || strings.Contains(p, reviewTitle) {
			t.Error(p)
		}
	}
}

func TestMergeCheckLeavesTheWorktreeAlone(t *testing.T) {
	for _, c := range []struct{ name, mainFile string }{{"sans conflit", "autre.txt"}, {"avec conflit", "code.txt"}} {
		t.Run(c.name, func(t *testing.T) {
			// Not parallel: gitIdentity changes the environment of the process.
			b, tk, wt := waitingFor(t, "relecteur")
			b.seed(t, c.mainFile, "principale\n")
			os.WriteFile(filepath.Join(wt, "brouillon.txt"), []byte("x"), 0o644)
			index := gitOutput(t, wt, "rev-parse", "--path-format=absolute", "--git-path", "index")
			head, status := gitOutput(t, wt, "rev-parse", "HEAD"), gitOutput(t, wt, "status", "--porcelain")
			before, _ := os.ReadFile(index)
			if n := b.pass(); n != 1 {
				t.Fatal("lancements :", n)
			}
			after, _ := os.ReadFile(index)
			if string(before) != string(after) || gitOutput(t, wt, "rev-parse", "HEAD") != head || gitOutput(t, wt, "status", "--porcelain") != status {
				t.Fatal("le worktree a changé")
			}
			if got, _ := b.s.Ticket(tk.ID); (got.Agent == "developpeur") != (c.mainFile == "code.txt") {
				t.Fatalf("%+v", got)
			}
		})
	}
}

// busySlot fills the only agent slot with a ticket whose run never ends.
func (b *bench) busySlot(t *testing.T) {
	t.Helper()
	if err := b.s.SetMaxAgents(1); err != nil {
		t.Fatal(err)
	}
	other := b.ticket(t, "bug", "Occupe la place")
	b.s.UpdateTicket(other.ID, func(x *store.Ticket) { x.Step, x.Agent, x.State = "developpement", "developpeur", "running" })
}

func TestMergeCheckTakesNoAgentSlot(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, tk, _ := waitingFor(t, "relecteur")
	b.busySlot(t)
	b.seed(t, "code.txt", "principale\n")
	b.pass()
	got, _ := b.s.Ticket(tk.ID)
	if got.Agent != "developpeur" || got.State != "idle" || len(b.f.callsOf("relecteur")) != 0 || len(b.f.callsOf("developpeur")) != 1 {
		t.Fatalf("%+v", got)
	}
	expect(t, b.returns(t, tk.ID), store.ReturnEarlyConflict)
}

func TestMergeCheckExpires(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, tk, _ := waitingFor(t, "relecteur")
	b.busySlot(t)
	if n := b.pass(); n != 1 {
		t.Fatal("vérification attendue :", n)
	}
	b.seed(t, "code.txt", "principale\n")
	b.advance(4 * time.Minute)
	if n := b.pass(); n != 0 {
		t.Fatal("résultat encore valable :", n)
	}
	b.advance(time.Minute)
	if n := b.pass(); n != 1 {
		t.Fatal("nouvelle vérification attendue :", n)
	}
	if got, _ := b.s.Ticket(tk.ID); got.Agent != "developpeur" {
		t.Fatalf("%+v", got)
	}
}

func TestMergeCheckFailureDoesNotHoldTheTicket(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, tk, _ := waitingFor(t, "relecteur")
	git(t, filepath.Join(b.data, "repos", "boutique"), "remote", "set-url", "origin", filepath.Join(t.TempDir(), "absent.git"))
	b.pass() // the check
	b.pass() // the Reviewer, at once
	if len(b.f.callsOf("relecteur")) != 1 || len(b.f.callsOf("developpeur")) != 1 || len(b.returns(t, tk.ID)) != 0 {
		t.Fatal(len(b.f.callsOf("relecteur")), b.returns(t, tk.ID))
	}
	evs, err := b.s.Events()
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if strings.Contains(ev.Message, "vérification du conflit avec la branche principale") {
			return
		}
	}
	t.Fatalf("échec absent du journal : %+v", evs)
}

// The fetch succeeds but the merge cannot be tried, for want of one of the two refs: that is not a conflict.
func TestMergeCheckOnAMissingRefSendsNothingBack(t *testing.T) {
	for _, c := range []struct {
		name      string
		mainGone  bool
		reviewers int    // without the main branch, the launch of the Reviewer fails on its own
		agent     string // the agent of the ticket afterwards
	}{{"branche du ticket", false, 1, "testeur"}, {"branche principale", true, 0, "relecteur"}} {
		t.Run(c.name, func(t *testing.T) {
			// Not parallel: gitIdentity changes the environment of the process.
			b, tk, wt := waitingFor(t, "relecteur")
			if c.mainGone {
				remote := gitOutput(t, filepath.Join(b.data, "repos", "boutique"), "remote", "get-url", "origin")
				git(t, remote, "branch", "-m", "main", "renommee")
			} else {
				git(t, wt, "branch", "-m", "renommee")
			}
			b.pass() // the check
			b.pass() // the Reviewer, at once
			got, _ := b.s.Ticket(tk.ID)
			if got.Agent != c.agent || len(b.f.callsOf("relecteur")) != c.reviewers ||
				len(b.f.callsOf("developpeur")) != 1 || len(b.returns(t, tk.ID)) != 0 {
				t.Fatalf("%+v %d %v", got, len(b.f.callsOf("relecteur")), b.returns(t, tk.ID))
			}
			evs, err := b.s.Events()
			if err != nil {
				t.Fatal(err)
			}
			for _, ev := range evs {
				if strings.Contains(ev.Message, "vérification du conflit avec la branche principale") {
					return
				}
			}
			t.Fatalf("échec absent du journal : %+v", evs)
		})
	}
}

// A run already started, taken up again after a question or a failure, is not checked.
func TestMergeCheckSkipsAResumedReview(t *testing.T) {
	for _, c := range []string{"réponse", "relance"} {
		t.Run(c, func(t *testing.T) {
			// Not parallel: gitIdentity changes the environment of the process.
			b, tk, _ := waitingFor(t, "relecteur")
			first := askedQuestion()
			if c == "relance" {
				first = cliError()
			}
			b.f.set("relecteur", first, out(`,"verdict":"ok"`))
			b.f.do("relecteur", func(string) {
				if len(b.f.callsOf("relecteur")) == 1 {
					b.seed(t, "code.txt", "principale\n")
				}
			})
			b.f.do("testeur", func(string) {})
			b.pass() // the check
			b.pass() // the first run
			if c == "réponse" {
				if err := b.e.Answer(tk.ID, "oui"); err != nil {
					t.Fatal(err)
				}
			}
			b.pass()
			if len(b.f.callsOf("relecteur")) != 2 || len(b.f.callsOf("developpeur")) != 1 {
				t.Fatal(len(b.f.callsOf("relecteur")), len(b.f.callsOf("developpeur")))
			}
		})
	}
}
