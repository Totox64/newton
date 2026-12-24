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
	"sync"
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
	t.Parallel()
	var q *qbench
	var ok, nextPassed atomic.Bool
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
			return s.Used == 0 && len(s.Running) == 0
		})
		ok.Store(true)
		if h.hook("true #w8") != "" {
			nextPassed.Store(true)
		}
		q.holdGroup(sliceOf(sp), tok, false, nil)
	})
	q.ticket(t, "feature", "A")
	q.drain()
	if !ok.Load() || !nextPassed.Load() {
		t.Fatalf("points rendus %v, commande suivante passée %v", ok.Load(), nextPassed.Load())
	}
}

// Critère 3 : la mesure n'est écrite qu'une fois le groupe vide, avec le pic de RAM et le CPU relevés alors.
func TestQuotaMeasureWaitsEmptyGroup(t *testing.T) {
	t.Parallel()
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

// Critère 5 : une commande en arrière-plan attend son tour comme les autres.
func TestBackgroundWaitsItsTurn(t *testing.T) {
	t.Parallel()
	var b *bench
	var once, passedAfter atomic.Bool
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if ticketOfSpec(sp) != 1 || once.Swap(true) {
			return
		}
		began := time.Now()
		a := h.run("sleep 1 #w8")
		done := make(chan struct{})
		go func() {
			defer close(done)
			if upd := h.hookBg("sleep 0 #w3"); upd != "" { // 8 + 3 > 10
				passedAfter.Store(time.Since(began) > 900*time.Millisecond) // le sleep 1 de la première est fini
				runShell(t, upd)
			}
		}()
		waitFor(t, "arrière-plan en file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
		if q := b.e.SchedForTest().Queue[0]; q.Weight != 3 {
			t.Errorf("file : %+v", q)
		}
		a.Wait()
		<-done
	})
	b.ticket(t, "feature", "A")
	b.drain()
	if !passedAfter.Load() {
		t.Fatal("la commande en arrière-plan a passé avant la fin de la première")
	}
}

// Critère 6 : une fois passée, une commande en arrière-plan ne tient aucun point ; la suivante passe.
func TestBackgroundHoldsNoPoints(t *testing.T) {
	t.Parallel()
	var b *bench
	var ok, nextOK atomic.Bool
	var once atomic.Bool
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		upd := h.hookBg("sleep 1 #w3")
		if upd == "" {
			return
		}
		c := exec.Command("sh", "-c", upd)
		c.Start()
		var ended atomic.Bool
		waited := make(chan struct{})
		go func() { c.Wait(); ended.Store(true); close(waited) }()
		defer func() { <-waited }()
		waitFor(t, "arrière-plan lancée", func() bool { return len(b.e.SchedForTest().Queue) == 0 })
		time.Sleep(200 * time.Millisecond)
		s := b.e.SchedForTest()
		ok.Store(s.Used == 0 && len(s.Running) == 0)
		if h.hook("true #w9") != "" { // 3 + 9 > 10 : ne passerait pas si la précédente comptait
			nextOK.Store(!ended.Load())
		}
	})
	b.ticket(t, "feature", "A")
	b.drain()
	if !ok.Load() || !nextOK.Load() {
		t.Fatalf("points libres %v, suivante passée pendant l'arrière-plan %v", ok.Load(), nextOK.Load())
	}
}

// Une commande en arrière-plan admise ne retient pas celles qui la suivent dans le même passage.
func TestBackgroundDoesNotBlockSameBatch(t *testing.T) {
	t.Parallel()
	var b *bench
	var once atomic.Bool
	var both atomic.Bool
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		a := h.run("sleep 1 #w9") // 1 point libre
		var got atomic.Int32
		go func() {
			if h.hookBg("true #w3") != "" {
				got.Add(1)
			}
		}()
		waitFor(t, "arrière-plan en file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
		go func() {
			if h.hook("true #w8") != "" {
				got.Add(1)
			}
		}()
		waitFor(t, "deux en file", func() bool { return len(b.e.SchedForTest().Queue) == 2 })
		a.Wait()
		waitFor(t, "les deux passent", func() bool { return got.Load() == 2 })
		both.Store(true)
	})
	b.ticket(t, "feature", "A")
	b.drain()
	if !both.Load() {
		t.Fatal("la seconde commande est restée bloquée")
	}
}

// Critère 7 : une commande en arrière-plan est mesurée comme les autres.
func TestBackgroundMeasured(t *testing.T) {
	t.Parallel()
	var once atomic.Bool
	b := scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		if upd := h.hookBg("sleep 0.3 #w3"); upd != "" {
			runShell(t, upd)
		}
	})
	b.ticket(t, "feature", "A")
	b.drain()
	runs, _ := b.s.RunsByTicket(1)
	m := waitMeasures(t, b.s, runs[0].ID, 1)[0]
	if m.Weight == nil || *m.Weight != 3 || m.WaitMS == nil || m.DurationMS < 250 {
		t.Fatalf("%+v", m)
	}
}

// Critères 6, 7 avec plafond : une commande en arrière-plan ne tient aucun point
// une fois son shell fini, et sa mesure n'est écrite qu'au groupe vide.
func TestBackgroundMeasuredWithQuota(t *testing.T) {
	t.Parallel()
	var q *qbench
	var once atomic.Bool
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		upd := h.hookBg("true #w3")
		if upd == "" {
			return
		}
		tok := tokenOf(t, upd)
		files := map[string]string{"memory.peak": "654321\n", "cpu.stat": "usage_usec 1500000\n"}
		q.holdGroup(sliceOf(sp), tok, true, files)
		runShell(t, upd)
		waitFor(t, "aucun point tenu par la commande en arrière-plan", func() bool {
			s := q.e.SchedForTest()
			return s.Used == 0 && len(s.Running) == 0
		})
		time.Sleep(400 * time.Millisecond)
		if s := q.e.SchedForTest(); s.Used != 0 || len(s.Running) != 0 {
			t.Errorf("points tenus pendant que le groupe est peuplé : %+v", s)
		}
		runs, _ := q.s.RunsByTicket(1)
		if ms, _ := q.s.MeasuresByRun(runs[0].ID); len(ms) != 0 {
			t.Errorf("mesure écrite avant le groupe vide : %+v", ms)
		}
		q.holdGroup(sliceOf(sp), tok, false, nil)
	})
	q.ticket(t, "feature", "A")
	q.drain()
	runs, _ := q.s.RunsByTicket(1)
	m := waitMeasures(t, q.s, runs[0].ID, 1)[0]
	if m.Weight == nil || *m.Weight != 3 || m.WaitMS == nil {
		t.Fatalf("poids/attente : %+v", m)
	}
	if m.PeakBytes == nil || *m.PeakBytes != 654321 || m.CPUMS == nil || *m.CPUMS != 1500 {
		t.Fatalf("pic/CPU : %+v", m)
	}
}

// Critère 9 : cas constaté. Deux serveurs de poids 3 laissés en arrière-plan par un agent ne bloquent ni lui ni l'autre.
func TestQuotaTwoServersDoNotBlock(t *testing.T) {
	t.Parallel()
	var q *qbench
	var barrier sync.WaitGroup
	barrier.Add(2)
	var passed atomic.Int32
	var maxUsed atomic.Int32
	release := make(chan struct{})
	var seenA atomic.Bool
	q = scriptedQuota(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		slice := sliceOf(sp)
		barrier.Done()
		barrier.Wait() // les deux agents sont en cours
		if ticketOfSpec(sp) == 1 {
			if seenA.Swap(true) {
				return
			}
			var toks []string
			for i := 0; i < 2; i++ {
				upd := h.hook("true #w3")
				tok := tokenOf(t, upd)
				q.holdGroup(slice, tok, true, nil)
				runShell(t, upd)
				toks = append(toks, tok)
				// Les points du serveur sont rendus à la fin de son shell, un instant après.
				waitFor(t, "points du serveur rendus", func() bool { return len(q.e.SchedForTest().Running) == 0 })
			}
			defer func() {
				<-release
				for _, tok := range toks {
					q.holdGroup(slice, tok, false, nil)
				}
			}()
		}
		if upd := h.hook("true #w3"); upd != "" {
			if u := int32(q.e.SchedForTest().Used); u > maxUsed.Load() {
				maxUsed.Store(u)
			}
			passed.Add(1)
			tok := tokenOf(t, upd)
			q.holdGroup(slice, tok, false, nil)
			runShell(t, upd)
		}
		if ticketOfSpec(sp) == 2 {
			waitFor(t, "les deux commandes ont passé", func() bool { return passed.Load() == 2 })
			close(release)
		}
	})
	q.project(t, "second")
	q.ticketOf(t, 1, "A")
	q.ticketOf(t, 2, "B")
	if n := q.e.Tick(context.Background()); n != 2 {
		t.Fatal("agents lancés :", n)
	}
	done := make(chan struct{})
	go func() { q.e.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("blocage")
	}
	if passed.Load() != 2 || maxUsed.Load() > 6 {
		t.Fatalf("passées %d, points max %d", passed.Load(), maxUsed.Load())
	}
}
