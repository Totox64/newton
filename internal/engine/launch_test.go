package engine_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/forge"
	"newton/internal/runner"
	"newton/internal/store"
)

// launches reads the runs of a ticket as "agent cause motive", from the run after on.
func (b *bench) launches(t *testing.T, ticket int64, after int) []string {
	t.Helper()
	runs, err := b.s.RunsByTicket(ticket)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range runs[min(after, len(runs)):] {
		out = append(out, r.Agent+" "+r.Cause+" "+r.Motive)
	}
	return out
}

func expect(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("lancements :\n%s\nattendus :\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func askedQuestion() runner.Result {
	return runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"question","question":"Quoi ?"}`)}
}

func cliError() runner.Result { return runner.Result{SessionID: "s", IsError: true, Text: "panne"} }

func TestLaunchWithoutAnyReturn(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", out(`,"touches_ui":true`))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if err := b.e.Validate(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	expect(t, b.launches(t, tk.ID, 0), "analyste premiere normal", "designer premiere normal", "architecte premiere normal",
		"developpeur premiere normal", "relecteur premiere normal", "testeur premiere normal")
}

func TestLaunchAfterAReturnOfTheTesterOrTheReviewer(t *testing.T) {
	t.Parallel()
	for agent, cause := range map[string]string{"testeur": "testeur", "relecteur": "relecteur"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			b := newBench(t)
			b.happy()
			b.f.set(agent, out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
			tk := b.ticket(t, "bug", "A")
			b.s.SetProjectAutonomous(1, true)
			b.drain()
			runs := b.launches(t, tk.ID, 0)
			before := slices.Index(runs, agent+" premiere normal") + 1
			want := []string{"developpeur " + cause + " normal", "relecteur " + cause + " normal", "testeur " + cause + " normal"}
			expect(t, b.launches(t, tk.ID, before)[:3], want...)
		})
	}
}

// inFix takes a ticket to the wait for its CI, then makes the CI report status once and wait. developer is what the
// Developer returns while fixing. The second result is the number of runs before the fix.
func (b *bench) inFix(t *testing.T, status forge.Status, developer ...runner.Result) (store.Ticket, int) {
	t.Helper()
	b.ff.set(open("pending"))
	tk := b.toCI(t, "A")
	before := len(b.launches(t, tk.ID, 0))
	b.ff.set(status, open("pending"))
	b.f.set("developpeur", developer...)
	return tk, before
}

func redCI() forge.Status       { return open("fail") }
func conflicting() forge.Status { return forge.Status{State: "OPEN", Mergeable: "CONFLICTING"} }

func TestLaunchAfterTheCIOrAConflict(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	for cause, status := range map[string]forge.Status{"ci": redCI(), "conflit": conflicting()} {
		t.Run(cause, func(t *testing.T) {
			b := newBench(t)
			tk, before := b.inFix(t, status, out(""))
			b.poll()
			expect(t, b.launches(t, tk.ID, before), "developpeur "+cause+" normal", "relecteur "+cause+" normal")
		})
	}
}

// The Reviewer refusing a fix does not open a cycle: the fix keeps its cause.
func TestLaunchAfterARefusedFix(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	for cause, status := range map[string]forge.Status{"ci": redCI(), "conflit": conflicting()} {
		t.Run(cause, func(t *testing.T) {
			b := newBench(t)
			tk, before := b.inFix(t, status, out(""))
			b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
			b.poll()
			expect(t, b.launches(t, tk.ID, before), "developpeur "+cause+" normal", "relecteur "+cause+" normal",
				"developpeur "+cause+" normal", "relecteur "+cause+" normal")
		})
	}
	for _, cause := range []string{"testeur", "utilisateur"} {
		t.Run(cause, func(t *testing.T) {
			b := newBench(t)
			b.happy()
			tk := b.ticket(t, "bug", "A")
			if cause == "testeur" {
				b.f.set("testeur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
				b.f.set("relecteur", out(`,"verdict":"ok"`), out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
			}
			b.drain()
			if err := b.e.Validate(tk.ID); err != nil {
				t.Fatal(err)
			}
			b.drain()
			before := 5 // analyst, architect, developer, reviewer, tester
			if cause == "utilisateur" {
				b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
				if err := b.e.SendBack(tk.ID, "corrige"); err != nil {
					t.Fatal(err)
				}
				b.drain()
			}
			expect(t, b.launches(t, tk.ID, before), "developpeur "+cause+" normal", "relecteur "+cause+" normal",
				"developpeur "+cause+" normal", "relecteur "+cause+" normal", "testeur "+cause+" normal")
		})
	}
}

func TestLaunchAfterTheUserSendsBack(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	t.Run("recette", func(t *testing.T) {
		b := newBench(t)
		b.happy()
		tk := b.ticket(t, "bug", "A")
		b.drain()
		b.e.Validate(tk.ID)
		b.drain()
		if err := b.e.SendBack(tk.ID, "corrige"); err != nil {
			t.Fatal(err)
		}
		b.drain()
		expect(t, b.launches(t, tk.ID, 5), "developpeur utilisateur normal", "relecteur utilisateur normal", "testeur utilisateur normal")
	})
	// The two other stops: CI files changed by the Developer, and no commit at all at the integration.
	for name, file := range map[string]string{"fichiers de CI": ".github/workflows/ci.yml", "sans commit": ""} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.happy()
			b.s.SetProjectAutonomous(1, true)
			b.ff.set(open("pending"))
			if file != "" {
				b.f.do("developpeur", func(dir string) { commitFile(t, dir, file, "x\n") })
			}
			tk := b.ticket(t, "bug", "A")
			b.drain()
			before := len(b.launches(t, tk.ID, 0))
			b.f.do("developpeur", func(string) {})
			if err := b.e.SendBack(tk.ID, "corrige"); err != nil {
				got, _ := b.s.Ticket(tk.ID)
				t.Fatalf("%v : %+v", err, got)
			}
			b.drain()
			expect(t, b.launches(t, tk.ID, before)[:1], "developpeur utilisateur normal")
		})
	}
}

func TestLaunchAfterAChangeRequest(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", out(`,"touches_ui":true`))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if err := b.e.RequestChange(tk.ID, "spec", "précise"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if err := b.e.Validate(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	expect(t, b.launches(t, tk.ID, 3), "analyste modification normal", "designer modification normal",
		"architecte modification normal", "developpeur premiere normal", "relecteur premiere normal", "testeur premiere normal")
}

func TestLaunchOfProjectRuns(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	b.sheetless()
	b.f.set("eclaireur", out(""))
	b.f.set("auditeur", audited())
	b.start(t)
	b.drain()
	runs, err := b.s.RunsByProject(1)
	if err != nil || len(runs) < 2 {
		t.Fatal(runs, err)
	}
	seen := map[string]bool{}
	for _, r := range runs {
		seen[r.Agent] = true
		if r.Cause != store.CauseNoTicket || r.Motive != store.MotiveNormal {
			t.Fatalf("%+v", r)
		}
	}
	if !seen["eclaireur"] || !seen["auditeur"] {
		t.Fatal(seen)
	}
}

// The motive never changes the cause: everything below happens while the Developer fixes a conflict.
func TestLaunchMotivesDuringAConflictFix(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	const first = "developpeur conflit normal"
	t.Run("question", func(t *testing.T) {
		b := newBench(t)
		tk, before := b.inFix(t, conflicting(), askedQuestion(), out(""))
		b.poll()
		if err := b.e.Answer(tk.ID, "ceci"); err != nil {
			t.Fatal(err)
		}
		b.drain()
		expect(t, b.launches(t, tk.ID, before), first, "developpeur conflit question", "relecteur conflit normal")
	})
	t.Run("échec relancé seul", func(t *testing.T) {
		b := newBench(t)
		tk, before := b.inFix(t, conflicting(), cliError(), out(""))
		b.poll()
		expect(t, b.launches(t, tk.ID, before), first, "developpeur conflit relance", "relecteur conflit normal")
	})
	t.Run("échec relancé par « Relancer »", func(t *testing.T) {
		b := newBench(t)
		tk, before := b.inFix(t, conflicting(), cliError(), cliError(), out(""))
		b.poll()
		if err := b.e.Retry(tk.ID); err != nil {
			t.Fatal(err)
		}
		b.drain()
		expect(t, b.launches(t, tk.ID, before), first, "developpeur conflit relance", "developpeur conflit relance", "relecteur conflit normal")
	})
	t.Run("quota", func(t *testing.T) {
		b := newBench(t)
		tk, before := b.inFix(t, conflicting(), quotaCut("s-quota", b.clock().Add(time.Hour).Unix()), out(""))
		b.poll()
		b.advance(2 * time.Hour)
		b.drain()
		expect(t, b.launches(t, tk.ID, before), first, "developpeur conflit reprise", "relecteur conflit normal")
	})
	t.Run("reprise de session refusée", func(t *testing.T) {
		b := newBench(t)
		b.twoSubs(t)
		b.weights(t, 1, map[int64]int{1: 5, 2: 0})
		tk, before := b.inFix(t, conflicting(), quotaCut("s-quota", b.clock().Add(time.Hour).Unix()),
			runner.Result{IsError: true, Text: "No conversation found"}, out(""))
		b.poll()
		b.transcriptOf(t, 1, "s-quota")
		b.weights(t, 1, map[int64]int{1: 5, 2: 3})
		b.drain()
		expect(t, b.launches(t, tk.ID, before), first, "developpeur conflit reprise", "developpeur conflit reprise", "relecteur conflit normal")
	})
	// Newton stops while the agent works: the runner reports a cancellation, or an error of its own.
	for name, failing := range map[string]bool{"arrêt de Newton": false, "arrêt de Newton, erreur du CLI": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			tk, before := b.inFix(t, conflicting(), out(""))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var release func()
			if failing {
				b.f.set("developpeur", cliError(), out(""))
				b.f.do("developpeur", func(string) { cancel() })
			} else {
				release = b.f.hold()
			}
			calls := len(b.f.callsOf("developpeur"))
			b.advance(30 * time.Second)
			deadline := time.Now().Add(10 * time.Second)
			for len(b.f.callsOf("developpeur")) == calls {
				if time.Now().After(deadline) {
					t.Fatal("correctif non lancé")
				}
				b.e.Tick(ctx)
				time.Sleep(5 * time.Millisecond)
			}
			cancel()
			b.e.Wait()
			if release != nil {
				release()
			}
			b.f.do("developpeur", func(string) {})
			b.e = engine.New(b.deps()) // restart
			if err := b.e.Recover(); err != nil {
				t.Fatal(err)
			}
			b.drain()
			expect(t, b.launches(t, tk.ID, before)[:2], first, "developpeur conflit reprise")
		})
	}
}
