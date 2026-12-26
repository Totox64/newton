package engine_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/store"
)

// mergeMain merges origin/main into the branch of dir, resolving every conflict, as the Developer is asked to.
func mergeMain(t *testing.T, dir string) {
	t.Helper()
	c := exec.Command("git", "merge", "--no-edit", "origin/main")
	c.Dir = dir
	if c.Run() == nil {
		return
	}
	for _, f := range strings.Fields(gitOutput(t, dir, "diff", "--name-only", "--diff-filter=U")) {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("résolu\n"), 0o644); err != nil {
			t.Error(err)
		}
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "--no-edit")
}

// lastBrief is the brief of the latest run of an agent.
func (b *bench) lastBrief(agent string) string {
	calls := b.f.callsOf(agent)
	return calls[len(calls)-1].Prompt
}

// developer integrates the main branch when asked to, and otherwise commits its own file; then is the hook of the
// ordinary runs, numbered from 1.
func (b *bench) developer(t *testing.T, then func(run int, dir string)) {
	runs := 0
	b.f.do("developpeur", func(dir string) {
		if strings.Contains(b.lastBrief("developpeur"), earlyTitle) {
			mergeMain(t, dir)
			return
		}
		runs++
		commitFile(t, dir, "code.txt", strings.Repeat("branche\n", runs))
		if then != nil {
			then(runs, dir)
		}
	})
}

// conflictBench is an autonomous bench whose Developer commits code.txt and integrates the main branch when asked.
func conflictBench(t *testing.T) *bench {
	t.Helper()
	gitIdentity(t)
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.ff.set(open("pending"))
	return b
}

// merged notes, at each run of an agent, whether the main branch is in the branch it works on.
func (b *bench) merged(agent string) *[]bool {
	out := new([]bool)
	b.f.do(agent, func(dir string) {
		c := exec.Command("git", "merge-base", "--is-ancestor", "origin/main", "HEAD")
		c.Dir = dir
		*out = append(*out, c.Run() == nil)
	})
	return out
}

// devLaunches leaves out the runs of the specification.
func (b *bench) devLaunches(t *testing.T, id int64) []string {
	t.Helper()
	var out []string
	for _, l := range b.launches(t, id, 0) {
		if !strings.HasPrefix(l, "analyste ") && !strings.HasPrefix(l, "architecte ") {
			out = append(out, l)
		}
	}
	return out
}

func TestEarlyConflictBeforeTheReview(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b := conflictBench(t)
	b.developer(t, func(int, string) { b.seed(t, "code.txt", "principale\n") })
	reviewed := b.merged("relecteur")
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	expect(t, b.devLaunches(t, tk.ID), "developpeur premiere normal", "developpeur conflit anticipé normal",
		"relecteur premiere normal", "testeur premiere normal")
	expect(t, b.returns(t, tk.ID), store.ReturnEarlyConflict)
	wantFull(t, b.lastBrief("relecteur"))
	if strings.Contains(b.lastBrief("relecteur"), fixTitle) || len(*reviewed) != 1 || !(*reviewed)[0] {
		t.Fatal(*reviewed, b.lastBrief("relecteur"))
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "ci" || got.Returns != 0 || got.HeldAgent != "" || got.CIFix {
		t.Fatalf("%+v", got)
	}
}

func TestEarlyConflictBeforeTheRecette(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b := conflictBench(t)
	b.developer(t, nil)
	var heads []string
	b.f.do("relecteur", func(dir string) {
		if heads = append(heads, headOf(t, dir)); len(heads) == 1 {
			b.seed(t, "code.txt", "principale\n")
		}
	})
	tested := b.merged("testeur")
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	expect(t, b.devLaunches(t, tk.ID), "developpeur premiere normal", "relecteur premiere normal",
		"developpeur conflit anticipé normal", "relecteur conflit anticipé normal", "testeur premiere normal")
	wantLimited(t, b.reviews(t, 2)[1], heads[0], "le conflit avec origin/main est résolu")
	if len(*tested) != 1 || !(*tested)[0] {
		t.Fatal(*tested)
	}
}

// The check runs again at each passage, after a return of the Reviewer, of the Tester or of the user.
func TestEarlyConflictAfterAReturn(t *testing.T) {
	for _, c := range []struct {
		origin, review string
		want           []string
	}{
		{"relecteur", afterReviewer, []string{"developpeur premiere normal", "relecteur premiere normal",
			"developpeur relecteur normal", "developpeur conflit anticipé normal", "relecteur relecteur normal",
			"testeur relecteur normal"}},
		{"testeur", afterTester, []string{"developpeur premiere normal", "relecteur premiere normal", "testeur premiere normal",
			"developpeur testeur normal", "developpeur conflit anticipé normal", "relecteur testeur normal",
			"testeur testeur normal"}},
		{"utilisateur", "", []string{"developpeur premiere normal", "relecteur premiere normal", "testeur premiere normal",
			"developpeur utilisateur normal", "developpeur conflit anticipé normal", "relecteur utilisateur normal",
			"testeur utilisateur normal"}},
	} {
		t.Run(c.origin, func(t *testing.T) {
			// Not parallel: gitIdentity changes the environment of the process.
			b := conflictBench(t)
			b.developer(t, func(run int, _ string) {
				if run == 2 {
					b.seed(t, "code.txt", "principale\n")
				}
			})
			if c.origin != "utilisateur" {
				b.f.set(c.origin, out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
			} else {
				b.s.SetProjectAutonomous(1, false)
			}
			tk := b.ticket(t, "feature", "Filtre")
			b.drain()
			if c.origin == "utilisateur" {
				b.toRecetteGate(t, tk.ID)
				if err := b.e.SendBack(tk.ID, "corrige"); err != nil {
					t.Fatal(err)
				}
				b.drain()
			}
			expect(t, b.devLaunches(t, tk.ID), c.want...)
			expect(t, b.returns(t, tk.ID), c.origin, store.ReturnEarlyConflict)
			if c.review != "" && !strings.Contains(b.lastBrief("relecteur"), c.review) {
				t.Error(b.lastBrief("relecteur"))
			}
		})
	}
}

func TestEarlyConflictOnlyAfterTheLastRunOfALongArchitecture(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	b, tk := splitBench(t, 12)
	b.ff.set(open("pending"))
	b.developer(t, func(run int, _ string) {
		if run == 1 {
			b.seed(t, "code.txt", "principale\n")
		}
	})
	b.drain()
	calls := b.f.callsOf("developpeur")
	if len(calls) != 4 {
		t.Fatal(len(calls))
	}
	for i, c := range calls {
		if strings.Contains(c.Prompt, earlyTitle) != (i == 3) {
			t.Errorf("exécution %d :\n%s", i+1, c.Prompt)
		}
	}
	expect(t, b.returns(t, tk.ID), store.ReturnEarlyConflict)
}

func TestEarlyConflictNeverResolvedStopsTheTicket(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b := conflictBench(t)
	resolve, runs := false, 0
	b.f.do("developpeur", func(dir string) {
		switch runs++; {
		case runs == 1:
			commitFile(t, dir, "code.txt", "branche\n")
			b.seed(t, "code.txt", "principale\n")
		case resolve:
			mergeMain(t, dir)
		}
	})
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "conflit avec origin/main 3 fois de suite") ||
		len(b.f.callsOf("developpeur")) != 3 || len(b.f.callsOf("relecteur")) != 0 {
		t.Fatalf("%+v, %d développeurs", got, len(b.f.callsOf("developpeur")))
	}
	expect(t, b.returns(t, tk.ID), store.ReturnEarlyConflict, store.ReturnEarlyConflict)
	resolve = true
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	got, _ = b.s.Ticket(tk.ID)
	if got.State != "ci" || got.CIFailures != 0 || len(b.f.callsOf("relecteur")) != 1 ||
		!strings.Contains(b.f.callsOf("developpeur")[3].Prompt, earlyTitle) {
		t.Fatalf("%+v", got)
	}
}

// After the recette, a conflict follows its own way: nothing is checked while it is fixed, even if it persists.
func TestNoEarlyCheckWhileFixingAnIntegrationConflict(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	tk, before := b.inFix(t, conflicting(), out(""))
	n := 0
	b.f.do("developpeur", func(dir string) {
		n++
		commitFile(t, dir, "correctif.txt", fmt.Sprintln(n))
	})
	b.seed(t, "code.txt", "principale\n")
	b.poll()
	expect(t, b.launches(t, tk.ID, before), "developpeur conflit normal", "relecteur conflit normal")
	expect(t, b.returns(t, tk.ID), store.ReturnConflit)
}
