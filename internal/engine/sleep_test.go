package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/measure"
	"newton/internal/runner"
)

// realWeights is scripted with the engine's own weights instead of the ones imposed by a test.
func realWeights(t *testing.T, script func(b *bench, h hooker)) *bench {
	t.Helper()
	b := newBench(t)
	self := newton(t)
	d := b.deps()
	d.Self = self
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		if agentOf(sp) == "analyste" {
			script(b, hooker{t: t, sock: filepath.Join(b.runDir, "hook.sock"), mark: sp.Mark, self: self})
		}
		return b.f.run(ctx, sp)
	}
	b.e = engine.New(d)
	t.Cleanup(b.e.CloseMeasureForTest)
	b.happy()
	return b
}

type decision struct {
	Permission string                   `json:"permissionDecision"`
	Reason     string                   `json:"permissionDecisionReason"`
	Updated    struct{ Command string } `json:"updatedInput"`
}

// cli does what the CLI does with a Bash call: the hook, then the command unless the hook denies it.
func cli(t *testing.T, sock, mark, self, command string, background bool) (decision, string) {
	t.Helper()
	in, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": command, "run_in_background": background}})
	var out bytes.Buffer
	measure.Hook(bytes.NewReader(in), &out, sock, []string{"NEWTON_RUN=" + mark}, self)
	var o struct {
		H decision `json:"hookSpecificOutput"`
	}
	if out.Len() > 0 {
		if err := json.Unmarshal(out.Bytes(), &o); err != nil {
			t.Error(err)
		}
	}
	switch {
	case o.H.Permission == "deny":
	case out.Len() == 0:
		exec.Command("sh", "-c", command).Run()
	default:
		exec.Command("sh", "-c", o.H.Updated.Command).Run()
	}
	return o.H, out.String()
}

// fill takes 9 of the 10 points and leaves a fourth command waiting. The returned channel closes once the
// waiting command is released.
func fill(t *testing.T, b *bench, h hooker) <-chan struct{} {
	t.Helper()
	for _, c := range []string{"go test ./a", "go test ./b", "go test ./c"} {
		h.hook(c)
	}
	released := make(chan struct{})
	go func() {
		h.hook("go test ./d")
		close(released)
	}()
	waitFor(t, "file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
	return released
}

func TestSleepAlonePassesWhenFull(t *testing.T) {
	t.Parallel()
	var released <-chan struct{}
	b := realWeights(t, func(b *bench, h hooker) {
		released = fill(t, b, h)
		before := b.e.SchedForTest()
		start := time.Now()
		d, _ := cli(t, h.sock, h.mark, h.self, "sleep 0.3", false)
		if d.Permission != "allow" || time.Since(start) > 3*time.Second {
			t.Errorf("sleep isolé : %+v, %s", d, time.Since(start))
		}
		if after := b.e.SchedForTest(); before.Used != 9 || after.Used != 9 || len(after.Queue) != 1 {
			t.Errorf("points : %d puis %d, file %d", before.Used, after.Used, len(after.Queue))
		}
		runs, _ := b.s.RunsByTicket(1)
		m := waitMeasures(t, b.s, runs[0].ID, 1)[0]
		if m.Command != "sleep 0.3" || m.Weight == nil || *m.Weight != 0 || m.WaitMS == nil || *m.WaitMS != 0 || m.DurationMS < 300 {
			t.Errorf("mesure : %+v", m)
		}
	})
	b.ticket(t, "feature", "A")
	b.drain()
	<-released
}

func TestMixedSleepIsRefused(t *testing.T) {
	t.Parallel()
	witness := filepath.Join(t.TempDir(), "temoin")
	var released <-chan struct{}
	var reasons []string
	b := realWeights(t, func(b *bench, h hooker) {
		released = fill(t, b, h)
		before, pending := b.e.SchedForTest(), b.e.PendingMeasuresForTest()
		for _, c := range []struct {
			command    string
			background bool
		}{
			{"sleep 0 && touch " + witness, false},
			{"touch " + witness + "; sleep 0", true},
			{"sleep 0; cat " + witness, false},
			{"until touch " + witness + "; do sleep 1; done", false},
			{"timeout 30 sh -c 'until touch " + witness + "; do sleep 1; done'", true},
		} {
			start := time.Now()
			d, out := cli(t, h.sock, h.mark, h.self, c.command, c.background)
			if d.Permission != "deny" || d.Updated.Command != "" || time.Since(start) > 3*time.Second {
				t.Errorf("%q : %q après %s", c.command, out, time.Since(start))
			}
			reasons = append(reasons, d.Reason)
		}
		after := b.e.SchedForTest()
		if after.Used != before.Used || len(after.Queue) != 1 || len(after.Running) != len(before.Running) || b.e.PendingMeasuresForTest() != pending {
			t.Errorf("le refus a touché la file : %+v", after)
		}
	})
	tk := b.ticket(t, "feature", "A")
	b.drain()
	<-released
	if _, err := os.Stat(witness); !os.IsNotExist(err) {
		t.Errorf("une commande refusée a été exécutée : %v", err)
	}
	if len(reasons) != 5 {
		t.Fatalf("refus : %d", len(reasons))
	}
	for _, want := range []string{"non exécutée", "`sleep`", "plusieurs appels Bash", "seul dans le sien", "boucle d'attente", "vérifie", "revérifie"} {
		if !strings.Contains(reasons[0], want) {
			t.Errorf("%q absent de %q", want, reasons[0])
		}
	}
	runs, _ := b.s.RunsByTicket(tk.ID)
	if len(runs) < 2 || runs[0].Status != "done" {
		t.Fatalf("le ticket n'avance pas après un refus : %+v", runs)
	}
	if got, _ := b.s.MeasuresByRun(runs[0].ID); len(got) != 0 {
		t.Errorf("mesures de commandes refusées : %+v", got)
	}
}

// An unknown run or an unreachable Newton refuses nothing: the original command runs.
func TestMixedSleepNotRefusedWithoutNewton(t *testing.T) {
	t.Parallel()
	b := realWeights(t, func(b *bench, h hooker) {
		for name, c := range map[string]struct{ sock, mark string }{
			"marqueur inconnu": {h.sock, "inconnu-9"},
			"socket absent":    {filepath.Join(t.TempDir(), "absent.sock"), h.mark},
		} {
			if _, out := cli(t, c.sock, c.mark, h.self, "sleep 0; echo ok", false); out != "" {
				t.Errorf("%s : %q", name, out)
			}
		}
	})
	b.ticket(t, "feature", "A")
	b.drain()
}
