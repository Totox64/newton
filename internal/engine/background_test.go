package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/measure"
	"newton/internal/quota"
	"newton/internal/runner"
)

// qbench : banc avec plafond simulé dont les agents jouent un script.
type qbench struct {
	*quotaBench
}

// scriptedQuota est scripted avec le plafond simulé (faux /sys/fs/cgroup).
func scriptedQuota(t *testing.T, script func(ctx context.Context, sp runner.Spec, h hooker)) *qbench {
	t.Helper()
	q := newQuotaBench(t)
	self := newton(t)
	d := q.deps()
	d.Self = self
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		script(ctx, sp, hooker{t: t, sock: filepath.Join(q.runDir, "hook.sock"), mark: sp.Mark, self: self})
		return q.f.run(ctx, sp)
	}
	q.e = engine.New(d)
	q.e.SetWeighForTest(weightOf)
	t.Cleanup(q.e.CloseMeasureForTest)
	q.happy()
	return &qbench{q}
}

var tokenInPrefix = regexp.MustCompile(` start-cmd \S+ ([0-9a-f]+) `)

// hookBg est hook avec run_in_background: true.
func (h hooker) hookBg(command string) string {
	in, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": command, "run_in_background": true}})
	var out bytes.Buffer
	measure.Hook(bytes.NewReader(in), &out, h.sock, []string{"NEWTON_RUN=" + h.mark}, h.self)
	return updatedCommand(h.t, out.Bytes())
}

func updatedCommand(t *testing.T, out []byte) string {
	if len(out) == 0 {
		return ""
	}
	var o struct {
		H struct {
			Updated struct{ Command string } `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &o); err != nil {
		t.Error(err)
	}
	return o.H.Updated.Command
}

// tokenOf lit le jeton dans le préfixe rendu par le hook.
func tokenOf(t *testing.T, upd string) string {
	m := tokenInPrefix.FindStringSubmatch(upd)
	if m == nil {
		t.Fatalf("pas de jeton dans %q", upd)
	}
	return m[1]
}

// holdGroup écrit l'état du sous-groupe de la commande, comme le noyau.
func (q *qbench) holdGroup(slice, tok string, populated bool, extra map[string]string) {
	dir := filepath.Join(q.sfs, userRoot, quota.SlicePath(slice), strings.TrimSuffix(slice, ".slice")+"-agent.scope", "cmd-"+tok)
	os.MkdirAll(dir, 0o755)
	p := "0"
	if populated {
		p = "1"
	}
	os.WriteFile(filepath.Join(dir, "cgroup.events"), []byte("populated "+p+"\nfrozen 0\n"), 0o644)
	for k, v := range extra {
		os.WriteFile(filepath.Join(dir, k), []byte(v), 0o644)
	}
}

// runShell lance la commande réécrite et rend la main à la fin du shell.
func runShell(t *testing.T, upd string) {
	t.Helper()
	if out, err := exec.Command("sh", "-c", upd).CombinedOutput(); err != nil {
		t.Fatalf("%v : %s", err, out)
	}
}

// Critères 1, 2 : le shell fini rend les points, même si le groupe reste peuplé ; la commande suivante passe.
func TestQuotaShellEndReleasesPoints(t *testing.T) {
	var q *qbench
	var ok, nextPassed atomic.Bool
	var groupEmptied atomic.Int64
	var nextAt atomic.Int64
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		upd := h.hook("true #w3")
		if upd == "" {
			return
		}
		tok := tokenOf(t, upd)
		q.holdGroup(sliceOf(sp), tok, true, nil)
		runShell(t, upd)
		waitFor(t, "points rendus à la fin du shell", func() bool {
			s := q.e.SchedForTest()
			return s.Used == 1 && len(s.Running) == 0
		})
		ok.Store(true)
		if h.hook("true #w7") != "" {
			nextAt.Store(time.Now().UnixNano())
			nextPassed.Store(true)
		}
		groupEmptied.Store(time.Now().UnixNano())
		q.holdGroup(sliceOf(sp), tok, false, nil)
	})
	q.ticket(t, "feature", "A")
	q.drain()
	if !ok.Load() || !nextPassed.Load() {
		t.Fatalf("points rendus %v, commande suivante passée %v", ok.Load(), nextPassed.Load())
	}
	if nextAt.Load() > groupEmptied.Load() {
		t.Fatal("la suivante a attendu")
	}
}

// Critère 3 : la mesure n'est écrite qu'une fois le groupe vide, avec le pic de RAM et le CPU relevés alors.
func TestQuotaMeasureWaitsEmptyGroup(t *testing.T) {
	var q *qbench
	var shellEnd, emptied atomic.Int64
	var once atomic.Bool
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return // un seul agent est joué : les suivants du ticket ne font rien
		}
		upd := h.hook("true #w3")
		if upd == "" {
			return
		}
		tok := tokenOf(t, upd)
		files := map[string]string{"memory.peak": "123456\n", "cpu.stat": "usage_usec 2500000\n"}
		q.holdGroup(sliceOf(sp), tok, true, files)
		runShell(t, upd)
		shellEnd.Store(time.Now().UnixNano())
		time.Sleep(600 * time.Millisecond)
		runs, _ := q.s.RunsByTicket(1)
		if ms, _ := q.s.MeasuresByRun(runs[0].ID); len(ms) != 0 {
			t.Errorf("mesure écrite avant le groupe vide : %+v", ms)
		}
		emptied.Store(time.Now().UnixNano())
		q.holdGroup(sliceOf(sp), tok, false, nil)
		waitMeasures(t, q.s, runs[0].ID, 1)
	})
	q.ticket(t, "feature", "A")
	q.drain()
	runs, _ := q.s.RunsByTicket(1)
	ms := waitMeasures(t, q.s, runs[0].ID, 1)
	m := ms[0]
	if m.PeakBytes == nil || *m.PeakBytes != 123456 || m.CPUMS == nil || *m.CPUMS != 2500 {
		t.Fatalf("pic/CPU : %+v", m)
	}
	if want := (emptied.Load() - shellEnd.Load()) / 1e6; m.DurationMS < want {
		t.Fatalf("durée %d ms, groupe vide après au moins %d ms", m.DurationMS, want)
	}
}
