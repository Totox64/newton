package engine_test

import (
	"encoding/json"
	"strings"
	"testing"

	"newton/internal/runner"
	"newton/internal/store"
)

const recetteTitle = "# Recette après correction"

// recettes returns the briefs given to the Tester, checking their number.
func (b *bench) recettes(t *testing.T, want int) []string {
	t.Helper()
	var out []string
	for _, c := range b.f.callsOf("testeur") {
		out = append(out, c.Prompt)
	}
	if len(out) != want {
		t.Fatalf("%d recettes, %d attendues", len(out), want)
	}
	return out
}

func wantLimitedRecette(t *testing.T, prompt, sha string) {
	t.Helper()
	for _, s := range []string{recetteTitle, "Commit vérifié à la passe précédente : " + sha + ".", "`git diff " + sha + "..HEAD`"} {
		if !strings.Contains(prompt, s) {
			t.Errorf("%q absent :\n%s", s, prompt)
		}
	}
}

func wantFullRecette(t *testing.T, prompt string) {
	t.Helper()
	if strings.Contains(prompt, recetteTitle) {
		t.Errorf("recette limitée au lieu d'une recette complète :\n%s", prompt)
	}
}

// tested returns the tested commit of the ticket, which must be known: otherwise a full recette would prove nothing.
func (b *bench) tested(t *testing.T, id int64) string {
	t.Helper()
	got, err := b.s.Ticket(id)
	if err != nil || got.TestedSHA == "" {
		t.Fatalf("aucun commit vérifié : %+v %v", got, err)
	}
	return got.TestedSHA
}

func TestRecetteRecordsTheTestedCommit(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	// A question, then a refused recette (no verdict), then "retour", then "ok".
	question := runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"question","question":"Quoi ?"}`)}
	b.f.set("testeur", question, out(""), out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	tk := b.ticket(t, "feature", "Filtre")
	var heads, recorded []string
	b.f.do("testeur", func(dir string) {
		got, _ := b.s.Ticket(tk.ID)
		heads, recorded = append(heads, headOf(t, dir)), append(recorded, got.TestedSHA)
	})
	b.drain()
	if err := b.e.Answer(tk.ID, "ceci"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if len(heads) != 4 {
		t.Fatal("recettes :", len(heads))
	}
	// Seen at the start of each run: nothing after the question nor the refused recette, then the "retour" one.
	if recorded[1] != "" || recorded[2] != "" || recorded[3] != heads[2] {
		t.Fatal(recorded, heads)
	}
	if got := b.tested(t, tk.ID); got != heads[3] || heads[3] == heads[2] {
		t.Fatal(got, heads)
	}
}

func TestRecetteAfterReturnsIsLimited(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, heads := reviewBench(t)
	b.f.set("testeur", out(`,"verdict":"retour"`), out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	b.ticket(t, "feature", "Filtre")
	b.drain()
	p := b.recettes(t, 3)
	wantFullRecette(t, p[0])
	wantLimitedRecette(t, p[1], (*heads)[0])
	wantLimitedRecette(t, p[2], (*heads)[1])
}

func TestRecetteWithoutNewCommitSaysSo(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.f.set("testeur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	runs := 0
	b.f.do("developpeur", func(dir string) {
		if runs++; runs == 1 {
			commitFile(t, dir, "code.txt", "x\n")
		}
	})
	b.ticket(t, "feature", "Filtre")
	b.drain()
	p := b.recettes(t, 2)[1]
	if !strings.Contains(p, recetteTitle) || !strings.Contains(p, "Rien n'a changé depuis ce commit") || strings.Contains(p, "git diff") {
		t.Fatal(p)
	}
}

func TestRecetteRelaunchedAfterQuestionOrFailureStaysLimited(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, heads := reviewBench(t)
	// Without a session ID, the answer cannot resume the session: the brief is written again.
	question := runner.Result{Structured: json.RawMessage(`{"status":"question","question":"Quoi ?"}`)}
	b.f.set("testeur", out(`,"verdict":"retour"`), question, out(""), out(`,"verdict":"ok"`))
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	if err := b.e.Answer(tk.ID, "ceci"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	for _, p := range b.recettes(t, 4)[1:] {
		wantLimitedRecette(t, p, (*heads)[0])
	}
}

func TestRecetteAfterStopAndRetryIsLimited(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, heads := reviewBench(t)
	back, ok := out(`,"verdict":"retour"`), out("")
	b.f.set("testeur", back, back, back, back, out(`,"verdict":"ok"`))
	// The fix of the fourth return fails twice: the ticket stops, then « Relancer » runs it again.
	broken := runner.Result{SessionID: "s"}
	b.f.set("developpeur", ok, ok, ok, ok, broken, broken, ok)
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	b.recettes(t, 4)
	if got, _ := b.s.Ticket(tk.ID); got.State != "failed" {
		t.Fatalf("%+v", got)
	}
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	wantLimitedRecette(t, b.recettes(t, 5)[4], (*heads)[3])
}

// The second Developer run of each case leaves the ticket in a state that requires a full recette.
func TestRecetteFallsBackToEveryCriterion(t *testing.T) {
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, b *bench, id int64, dir string)
	}{
		{"branche réécrite", func(t *testing.T, b *bench, _ int64, dir string) {
			git(t, dir, "commit", "--amend", "-m", "récrit")
		}},
		{"aucun commit retenu", func(t *testing.T, b *bench, id int64, _ string) {
			b.s.UpdateTicket(id, func(x *store.Ticket) { x.TestedSHA = "" })
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Not parallel: gitIdentity changes the environment of the process.
			b, _ := reviewBench(t)
			b.f.set("testeur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
			tk := b.ticket(t, "feature", "Filtre")
			runs := 0
			b.f.do("developpeur", func(dir string) {
				if runs++; runs == 1 {
					commitFile(t, dir, "code.txt", "x\n")
					return
				}
				b.tested(t, tk.ID)
				c.spoil(t, b, tk.ID, dir)
			})
			b.drain()
			wantFullRecette(t, b.recettes(t, 2)[1])
		})
	}
}

func TestRecetteAfterRedoneArchitectureIsFull(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.f.set("testeur", out(`,"verdict":"retour"`))
	tk := b.ticket(t, "feature", "Filtre")
	b.pauseOnDeveloperRun(t, tk.ID, 5)
	b.drain()
	b.tested(t, tk.ID)
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) {
		x.Step, x.Agent, x.State, x.Paused = "specification", "architecte", "idle", false
	})
	b.f.set("testeur", out(`,"verdict":"ok"`))
	b.drain()
	wantFullRecette(t, b.recettes(t, 5)[4])
}

// A full recette which returns the ticket is followed by a recette limited from its own commit.
func TestRecetteAfterRecetteSendBackIsFullThenLimited(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, heads := reviewBench(t)
	b.s.SetProjectAutonomous(1, false)
	b.f.set("testeur", out(`,"verdict":"ok"`), out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	tk := b.ticket(t, "feature", "Filtre")
	b.toRecetteGate(t, tk.ID)
	b.tested(t, tk.ID)
	if err := b.e.SendBack(tk.ID, "trop petit"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	p := b.recettes(t, 3)
	wantFullRecette(t, p[1])
	wantLimitedRecette(t, p[2], (*heads)[1])
}

func TestRecetteAfterCIFilesSendBackIsFull(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.f.set("testeur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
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
	b.tested(t, tk.ID)
	if err := b.e.SendBack(tk.ID, "pas la CI"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	wantFullRecette(t, b.recettes(t, 2)[1])
}

func TestRecetteAfterNoCommitSendBackIsFull(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	b, _ := reviewBench(t)
	b.f.do("developpeur", func(string) {})
	tk := b.ticket(t, "feature", "Rien")
	b.drain()
	b.tested(t, tk.ID)
	b.f.do("developpeur", func(dir string) { commitFile(t, dir, "code.txt", "x\n") })
	if err := b.e.SendBack(tk.ID, "il faut commiter"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	wantFullRecette(t, b.recettes(t, 2)[1])
}
