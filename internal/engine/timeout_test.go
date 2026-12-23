package engine_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
)

const cutTitle = "# Tentative précédente coupée"

func TestBuildPromptTimedOut(t *testing.T) {
	for _, agent := range []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur"} {
		b := brief(agent)
		if p := engine.BuildPrompt(b); strings.Contains(p, cutTitle) {
			t.Errorf("%s : section présente sans tentative coupée", agent)
		}
		b.TimedOut = &store.Run{DurationMS: 3_611_000}
		p := engine.BuildPrompt(b)
		for _, s := range []string{cutTitle, "coupée après 60 min", "durée maximale", "Ne refais pas la même chose"} {
			if !strings.Contains(p, s) {
				t.Errorf("%s : %q absent de la consigne", agent, s)
			}
		}
	}
}

func TestBuildPromptTimedOutDuration(t *testing.T) {
	after := regexp.MustCompile(`coupée après ([^:]+) :`)
	for ms, want := range map[int64]string{3_611_000: "60 min", 3_820_000: "64 min", 60_000: "1 min", 45_000: "45 s", 400: "1 s", 0: ""} {
		b := brief("testeur")
		b.TimedOut = &store.Run{DurationMS: ms}
		p := engine.BuildPrompt(b)
		got := ""
		if m := after.FindStringSubmatch(p); m != nil {
			got = m[1]
		}
		if got != want || !strings.Contains(p, "a été coupée") {
			t.Errorf("%d ms : durée %q, attendu %q", ms, got, want)
		}
	}
}

// failing rebuilds the engine so that the successive runs of agent end with the given errors (nil: none).
func (b *bench) failing(agent string, errs ...error) {
	d := b.deps()
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		res, err := b.f.run(ctx, sp)
		if agentOf(sp) == agent && len(errs) > 0 {
			err, errs = errs[0], errs[1:]
		}
		return res, err
	}
	b.e = engine.New(d)
}

// cut is what a run stopped after ms milliseconds reports.
func cut(ms int64) runner.Result { return runner.Result{SessionID: "s-cut", DurationMS: ms} }

// tickOnce runs a single engine pass, so that an automatic retry does not start yet.
func (b *bench) tickOnce() {
	b.e.Tick(context.Background())
	b.e.Wait()
}

// wantReason checks that a prompt is a fresh, complete one that reports a cut after the given duration.
func wantReason(t *testing.T, sp runner.Spec, after string) {
	t.Helper()
	if sp.Resume != "" || !strings.Contains(sp.Prompt, "description de A") ||
		!strings.Contains(sp.Prompt, "coupée après "+after+" :") || !strings.Contains(sp.Prompt, "Ne refais pas la même chose") {
		t.Fatalf("motif attendu (%s) : resume=%q\n%s", after, sp.Resume, sp.Prompt)
	}
}

func wantNoReason(t *testing.T, sp runner.Spec) {
	t.Helper()
	if strings.Contains(sp.Prompt, cutTitle) {
		t.Fatalf("motif inattendu :\n%s", sp.Prompt)
	}
}

func TestAutomaticRetryIsToldAboutTimeout(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.f.set("analyste", cut(3_611_000), out(""))
	b.failing("analyste", runner.ErrTimeout)
	b.ticket(t, "feature", "A")
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 {
		t.Fatalf("%d appels", len(c))
	}
	wantNoReason(t, c[0])
	wantReason(t, c[1], "60 min")
	// The next agent is not told.
	next := b.f.callsOf("architecte")
	if len(next) == 0 {
		t.Fatal("l'agent suivant n'a pas tourné")
	}
	wantNoReason(t, next[0])
}

func TestManualRetryIsToldAboutLastTimeout(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.f.set("analyste", cut(3_611_000), cut(3_820_000), out(""))
	b.failing("analyste", runner.ErrTimeout, runner.ErrTimeout)
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "failed" || len(b.f.callsOf("analyste")) != 2 {
		t.Fatalf("%+v, %d appels", got, len(b.f.callsOf("analyste")))
	}
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.s.Ticket(tk.ID); got.Retries != 0 || got.Error != "" {
		t.Fatalf("%+v", got)
	}
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 3 {
		t.Fatalf("%d appels", len(c))
	}
	wantReason(t, c[2], "64 min")
}

// A later pass of the same agent, after it has delivered its result, is not told.
func TestTimeoutForgottenAfterSuccess(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true) // so that the developer runs without waiting for an approval
	b.f.set("developpeur", cut(3_611_000), out(""))
	b.f.set("relecteur", out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	b.failing("developpeur", runner.ErrTimeout)
	b.ticket(t, "feature", "A")
	b.drain()
	c := b.f.callsOf("developpeur")
	if len(c) != 3 {
		t.Fatalf("%d appels", len(c))
	}
	wantReason(t, c[1], "60 min")
	wantNoReason(t, c[2])
}

// An attempt stopped by Newton itself (clean stop or crash) does not hide the earlier cut.
func TestTimeoutSurvivesNewtonStop(t *testing.T) {
	t.Run("arrêt propre", func(t *testing.T) {
		b := newBench(t)
		b.happy()
		b.f.set("analyste", cut(3_611_000), cut(5_000), out(""))
		b.failing("analyste", runner.ErrTimeout, runner.ErrCanceled)
		b.ticket(t, "feature", "A")
		b.drain()
		c := b.f.callsOf("analyste")
		if len(c) != 3 {
			t.Fatalf("%d appels", len(c))
		}
		wantReason(t, c[2], "60 min")
	})
	t.Run("arrêt brutal", func(t *testing.T) {
		b := newBench(t)
		b.happy()
		b.f.set("analyste", cut(3_611_000), out(""))
		b.failing("analyste", runner.ErrTimeout)
		tk := b.ticket(t, "feature", "A")
		b.tickOnce()
		// The retry is started, then Newton dies before it ends.
		b.s.Claim(tk.ID, "idle")
		b.s.StartRun(tk.ID, 1, "analyste", "opus")
		if n, err := b.s.InterruptRunning(); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		b.drain()
		c := b.f.callsOf("analyste")
		if len(c) != 2 {
			t.Fatalf("%d appels", len(c))
		}
		wantReason(t, c[1], "60 min")
	})
}

// A quota cut after a timeout: the session is resumed as usual when its transcript is reachable, else the fresh
// session on the other subscription is told about the timeout.
func TestTimeoutThenQuota(t *testing.T) {
	for _, transcript := range []bool{true, false} {
		name := map[bool]string{true: "reprise", false: "transcript absent"}[transcript]
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.happy()
			b.twoSubs(t)
			b.weights(t, 1, map[int64]int{1: 5, 2: 0})
			b.f.set("analyste", cut(3_611_000), quotaCut("s-quota", b.clock().Add(time.Hour).Unix()), out(""))
			b.failing("analyste", runner.ErrTimeout)
			b.ticket(t, "feature", "A")
			b.drain()
			if transcript {
				b.transcriptOf(t, 1, "s-quota")
				b.advance(2 * time.Hour)
			} else {
				b.weights(t, 1, map[int64]int{1: 5, 2: 3})
			}
			b.drain()
			c := b.f.callsOf("analyste")
			if len(c) != 3 {
				t.Fatalf("%d appels", len(c))
			}
			if !transcript {
				wantReason(t, c[2], "60 min")
			} else if c[2].Resume != "s-quota" || c[2].Prompt != "Reprends là où tu t'es arrêté." {
				t.Fatalf("%+v", c[2])
			}
		})
	}
}

// A resume under another subscription that times out is recorded as refused: the fresh session is told anyway.
func TestTimedOutResumeOnOtherSubscription(t *testing.T) {
	b, tk, _ := cutOnA(t)
	b.transcriptOf(t, 1, "s-quota")
	b.f.set("analyste", cut(3_611_000), out(""))
	b.failing("analyste", runner.ErrTimeout)
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 3 || c[1].Resume == "" {
		t.Fatalf("%+v", c)
	}
	if runs, _ := b.s.RunsByTicket(tk.ID); runs[1].Status != "refused" {
		t.Fatalf("%+v", runs)
	}
	wantReason(t, c[2], "60 min")
}

func TestOtherFailureCarriesNoReason(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.f.set("analyste", cut(3_611_000), out(""))
	b.failing("analyste", errors.New("erreur passagère"))
	b.ticket(t, "feature", "A")
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 {
		t.Fatalf("%d appels", len(c))
	}
	wantNoReason(t, c[1])
}

// Another failure after the cut does not erase it: the agent still has not delivered anything.
func TestTimeoutSurvivesOtherFailure(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.f.set("analyste", cut(3_611_000), cut(5_000), out(""))
	b.failing("analyste", runner.ErrTimeout, errors.New("erreur passagère"))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 3 {
		t.Fatalf("%d appels", len(c))
	}
	wantReason(t, c[2], "60 min")
}

// The real launcher, a short maximum duration and a fake CLI that stops answering: the error text it records is the
// one that is recognised, for the automatic retry and for the manual one.
func TestRealTimeoutIsReportedToRetries(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakeclaude")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/fakeclaude").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	scen := t.TempDir()
	os.WriteFile(filepath.Join(scen, "analyste.jsonl"), []byte(`{"type":"system","subtype":"init","session_id":"s-cut"}`+"\n"), 0o644)
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", scen)
	t.Setenv("FAKECLAUDE_SLEEP_MS", "5000")

	b := newBench(t)
	var prompts []string
	d := b.deps()
	d.ClaudeBin = bin
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		prompts = append(prompts, sp.Prompt)
		sp.Timeout = 400 * time.Millisecond
		return runner.Run(ctx, sp)
	}
	b.e = engine.New(d)
	tk := b.ticket(t, "feature", "A")
	b.drain()
	r, err := b.s.Run(1)
	if err != nil || r.Status != "failed" || !strings.HasPrefix(r.Error, runner.ErrTimeout.Error()) {
		t.Fatalf("%+v %v", r, err)
	}
	if err := b.e.Retry(tk.ID); err != nil {
		t.Fatal(err)
	}
	b.tickOnce()
	if len(prompts) != 3 {
		t.Fatalf("%d appels", len(prompts))
	}
	if strings.Contains(prompts[0], cutTitle) {
		t.Fatalf("motif inattendu :\n%s", prompts[0])
	}
	for _, p := range prompts[1:] {
		if !strings.Contains(p, cutTitle) || !strings.Contains(p, "Ne refais pas la même chose") {
			t.Fatalf("motif absent :\n%s", p)
		}
	}
}

// No agent, on a ticket or on a project, is launched with a maximum duration.
func TestAgentRunsHaveNoTimeout(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.sheetless()
	b.f.set("eclaireur", out(""))
	b.f.set("analyste", out(`,"touches_ui":true`))
	b.f.set("auditeur", audited())
	b.s.SetProjectAutonomous(1, true)
	b.ticket(t, "feature", "A")
	b.drain()
	if err := b.s.SetNewton(1, true); err != nil {
		t.Fatal(err)
	}
	b.start(t)
	b.drain()
	for _, agent := range []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur", "eclaireur", "auditeur"} {
		calls := b.f.callsOf(agent)
		if len(calls) == 0 {
			t.Errorf("%s : jamais lancé", agent)
		}
		for _, sp := range calls {
			if sp.Timeout != 0 {
				t.Errorf("%s : durée maximale %s", agent, sp.Timeout)
			}
		}
	}
}

// The real launcher and a fake CLI, two hours of which are already elapsed (simulated through Waited): the run goes
// to its end. The Auditor shares the Scout's path (projectrun.go).
func TestLongRunIsNotCut(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakeclaude")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/fakeclaude").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	scen := t.TempDir()
	for _, agent := range []string{"analyste", "eclaireur"} {
		line := `{"type":"result","is_error":false,"result":"ok","session_id":"s","structured_output":{"status":"done","section":"PARTIE"}}`
		os.WriteFile(filepath.Join(scen, agent+".jsonl"), []byte(line+"\n"), 0o644)
	}
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", scen)
	t.Setenv("FAKECLAUDE_SLEEP_MS", "500")

	for _, agent := range []string{"analyste", "eclaireur"} {
		t.Run(agent, func(t *testing.T) {
			b := newBench(t)
			d := b.deps()
			d.ClaudeBin = bin
			d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
				sp.Waited = func() time.Duration { return -2 * time.Hour }
				return runner.Run(ctx, sp)
			}
			b.e = engine.New(d)
			if agent == "analyste" {
				b.ticket(t, "feature", "A")
			} else {
				b.sheetless()
			}
			b.tickOnce()
			r, err := b.s.Run(1)
			if err != nil || r.Agent != agent || r.Status != "done" || r.Error != "" {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}
