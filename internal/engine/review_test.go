package engine_test

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"newton/internal/forge"
	"newton/internal/runner"
	"newton/internal/store"
)

func headOf(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Error(err)
	}
	return strings.TrimSpace(string(out))
}

func TestReviewRecordsTheReviewedCommit(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	b := newBench(t)
	b.happy()
	n := 0
	b.f.do("developpeur", func(dir string) { n++; commitFile(t, dir, "code.txt", strings.Repeat("x\n", n)) })
	// A question, then a refused review (no verdict), then "retour", then "ok".
	question := runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"question","question":"Quoi ?"}`)}
	b.f.set("relecteur", question, out(""), out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	tk := b.ticket(t, "feature", "Filtre")
	var heads, recorded []string
	b.f.do("relecteur", func(dir string) {
		got, _ := b.s.Ticket(tk.ID)
		heads, recorded = append(heads, headOf(t, dir)), append(recorded, got.ReviewedSHA)
	})
	b.s.SetProjectAutonomous(1, true)
	b.ff.set(open("pending"))
	b.drain()
	if err := b.e.Answer(tk.ID, "ceci"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if len(heads) != 4 {
		t.Fatal("revues :", len(heads))
	}
	// Seen at the start of each run: nothing after the question nor the refused review, then the "retour" one.
	if recorded[1] != "" || recorded[2] != "" || recorded[3] != heads[2] {
		t.Fatal(recorded, heads)
	}
	if got, _ := b.s.Ticket(tk.ID); got.ReviewedSHA != heads[3] || heads[3] == heads[2] {
		t.Fatal(got.ReviewedSHA, heads)
	}
}

const (
	reviewTitle = "# Revue après correction"
	fixTitle    = "# Correctif de CI ou de conflit"
)

// reviewBench is a bench whose Developer commits at each run, noting the commit it leaves behind.
func reviewBench(t *testing.T) (b *bench, heads *[]string) {
	t.Helper()
	gitIdentity(t)
	b = newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.ff.set(open("pending"))
	heads = new([]string)
	b.f.do("developpeur", func(dir string) {
		commitFile(t, dir, "code.txt", strings.Repeat("x\n", len(*heads)+1))
		*heads = append(*heads, headOf(t, dir))
	})
	return b, heads
}

// pauseOnDeveloperRun makes the Developer commit at each run and pauses the ticket during the n-th one: the user is
// the only one who stops a loop of returns.
func (b *bench) pauseOnDeveloperRun(t *testing.T, id int64, n int) {
	runs := 0
	b.f.do("developpeur", func(dir string) {
		runs++
		commitFile(t, dir, "code.txt", strings.Repeat("x\n", runs))
		if runs == n {
			if err := b.e.SetPaused(id, true); err != nil {
				t.Error(err)
			}
		}
	})
}

func (b *bench) reviews(t *testing.T, want int) []string {
	t.Helper()
	var out []string
	for _, c := range b.f.callsOf("relecteur") {
		out = append(out, c.Prompt)
	}
	if len(out) != want {
		t.Fatalf("%d revues, %d attendues", len(out), want)
	}
	return out
}

func wantLimited(t *testing.T, prompt, sha, check string) {
	t.Helper()
	for _, s := range []string{reviewTitle, "git log --cc --reverse " + sha + "..HEAD --not origin/main", check} {
		if !strings.Contains(prompt, s) {
			t.Errorf("%q absent :\n%s", s, prompt)
		}
	}
}

func wantFull(t *testing.T, prompt string) {
	t.Helper()
	if strings.Contains(prompt, reviewTitle) {
		t.Errorf("revue limitée au lieu d'une revue complète :\n%s", prompt)
	}
}

const (
	afterReviewer = "chaque remarque bloquante de la passe de revue précédente"
	afterTester   = "chaque échec de la recette"
)

func TestReviewAfterReturnsIsLimited(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, heads := reviewBench(t)
	b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	b.f.set("testeur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	b.ticket(t, "feature", "Filtre")
	b.drain()
	p := b.reviews(t, 3)
	wantFull(t, p[0])
	wantLimited(t, p[1], (*heads)[0], afterReviewer)
	wantLimited(t, p[2], (*heads)[1], afterTester)
}

func TestReviewAfterStopAndRetryIsLimited(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, heads := reviewBench(t)
	back, ok := out(`,"verdict":"retour"`), out("")
	b.f.set("relecteur", back, back, back, back, out(`,"verdict":"ok"`))
	// The fix of the fourth return fails twice: the ticket stops, then « Relancer » runs it again.
	broken := runner.Result{SessionID: "s"}
	b.f.set("developpeur", ok, ok, ok, ok, broken, broken, ok)
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	b.reviews(t, 4)
	if got, _ := b.s.Ticket(tk.ID); got.State != "failed" {
		t.Fatalf("%+v", got)
	}
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	wantLimited(t, b.reviews(t, 5)[4], (*heads)[3], afterReviewer)
}

// The second Developer run of each case leaves the ticket in a state that requires a full review.
func TestReviewFallsBackToTheWholeDiff(t *testing.T) {
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, b *bench, id int64, dir string)
	}{
		{"branche réécrite", func(t *testing.T, b *bench, _ int64, dir string) {
			git(t, dir, "commit", "--amend", "-m", "récrit")
		}},
		{"aucun commit retenu", func(t *testing.T, b *bench, id int64, _ string) {
			b.s.UpdateTicket(id, func(x *store.Ticket) { x.ReviewedSHA = "" })
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Not parallel: gitIdentity changes the environment of the process.
			b, _ := reviewBench(t)
			b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
			tk := b.ticket(t, "feature", "Filtre")
			runs := 0
			b.f.do("developpeur", func(dir string) {
				if runs++; runs == 1 {
					commitFile(t, dir, "code.txt", "x\n")
					return
				}
				c.spoil(t, b, tk.ID, dir)
			})
			b.drain()
			wantFull(t, b.reviews(t, 2)[1])
		})
	}
}

func TestReviewAfterRedoneArchitectureIsFull(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.f.set("relecteur", out(`,"verdict":"retour"`))
	tk := b.ticket(t, "feature", "Filtre")
	b.pauseOnDeveloperRun(t, tk.ID, 5)
	b.drain()
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.Step, x.Agent, x.State, x.Paused = "specification", "architecte", "idle", false
	})
	b.f.set("relecteur", out(`,"verdict":"ok"`))
	b.drain()
	wantFull(t, b.reviews(t, 5)[4])
}

func TestReviewAfterRecetteSendBackIsFull(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.s.SetProjectAutonomous(1, false)
	tk := b.ticket(t, "feature", "Filtre")
	b.toRecetteGate(t, tk.ID)
	if err := b.e.SendBack(tk.ID, "trop petit"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	wantFull(t, b.reviews(t, 2)[1])
}

func TestReviewAfterCIFilesSendBackIsFull(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	runs := 0
	b.f.do("developpeur", func(dir string) {
		switch runs++; runs {
		case 1:
			commitFile(t, dir, "code.txt", "x\n")
		case 2:
			commitFile(t, dir, ".github/workflows/ci.yml", "x\n")
		default:
			git(t, dir, "rm", "-q", ".github/workflows/ci.yml")
			git(t, dir, "commit", "-m", "retire la CI")
		}
	})
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	if err := b.e.SendBack(tk.ID, "pas la CI"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	wantFull(t, b.reviews(t, 2)[1])
}

func TestReviewAfterNoCommitSendBackIsFull(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.f.do("developpeur", func(string) {})
	tk := b.ticket(t, "feature", "Rien")
	b.drain()
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "code.txt", "x\n") })
	if err := b.e.SendBack(tk.ID, "il faut commiter"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	wantFull(t, b.reviews(t, 2)[1])
}

func TestReviewWithoutNewCommitSaysSo(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	runs := 0
	b.f.do("developpeur", func(dir string) {
		if runs++; runs == 1 {
			commitFile(t, dir, "code.txt", "x\n")
		}
	})
	b.ticket(t, "feature", "Filtre")
	b.drain()
	if p := b.reviews(t, 2)[1]; !strings.Contains(p, reviewTitle) || !strings.Contains(p, "Rien n'a changé depuis ce commit") {
		t.Fatal(p)
	}
}

func TestReviewOfCIFixKeepsItsOwnSection(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.ff.set(forge.Status{State: "OPEN", Mergeable: "MERGEABLE", HeadSHA: "sha-rouge",
		Checks: []forge.Check{{Name: "test", Bucket: "fail"}}}, open("pending"))
	b.f.set("relecteur", out(`,"verdict":"ok"`), out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	b.ticket(t, "feature", "Filtre")
	b.drain()
	b.poll()
	for _, p := range b.reviews(t, 3)[1:] {
		wantFull(t, p)
		if !strings.Contains(p, fixTitle) || !strings.Contains(p, "git diff sha-rouge..HEAD") {
			t.Error(p)
		}
	}
}

func TestLimitedReviewStillListsEveryTouchedTest(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.seed(t, "total_test.go", "package x\n")
	runs := 0
	b.f.do("developpeur", func(dir string) {
		if runs++; runs == 1 {
			commitFile(t, dir, "total_test.go", "package x // changé\n")
			return
		}
		commitFile(t, dir, "code.txt", "x\n")
	})
	back := out("")
	back.Structured = json.RawMessage(`{"status":"done","verdict":"retour","section":"total_test.go : justifié"}`)
	b.f.set("relecteur", back, runner_ok("revue sans le chemin"), runner_ok("total_test.go : justifié"))
	b.ticket(t, "feature", "Total")
	b.drain()
	p := b.reviews(t, 3)
	for _, x := range p[1:] {
		if !strings.Contains(x, reviewTitle) || !strings.Contains(x, "- total_test.go") {
			t.Error(x)
		}
	}
}
