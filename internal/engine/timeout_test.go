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
	"newton/internal/runner"
)

const cutTitle = "# Tentative précédente coupée"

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

// A run recorded as cut for exceeding its maximum duration (before the limit was removed) is not reported to the next
// ones: their prompt is the usual one. Its error stays readable.
func TestOldTimeoutIsNotReported(t *testing.T) {
	t.Parallel()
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
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 3 {
		t.Fatalf("%d appels", len(c))
	}
	for i, sp := range c {
		if sp.Resume != "" || sp.Prompt != c[0].Prompt || strings.Contains(sp.Prompt, cutTitle) {
			t.Fatalf("appel %d : resume=%q\n%s", i+1, sp.Resume, sp.Prompt)
		}
	}
	if r, err := b.s.Run(1); err != nil || r.Status != "failed" || r.Error != runner.ErrTimeout.Error() {
		t.Fatalf("%+v %v", r, err)
	}
}

// No agent, on a ticket or on a project, is launched with a maximum duration.
func TestAgentRunsHaveNoTimeout(t *testing.T) {
	t.Parallel()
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
	// Not parallel: the test changes the environment of the process.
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
