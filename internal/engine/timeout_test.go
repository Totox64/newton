package engine_test

import (
	"context"
	"regexp"
	"strings"
	"testing"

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
