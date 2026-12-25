package engine_test

import (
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

// groupFile is the path of a file of the group of a command in the fake sysfs.
func (q *qbench) groupFile(slice, tok, name string) string {
	return filepath.Join(q.sfs, userRoot, quota.SlicePath(slice), strings.TrimSuffix(slice, ".slice")+"-agent.scope", "cmd-"+tok, name)
}

// holdGroup écrit l'état du sous-groupe de la commande, comme le noyau.
func (q *qbench) holdGroup(slice, tok string, populated bool, extra map[string]string) {
	dir := q.groupFile(slice, tok, "")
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

// Once the shell has ended, idle processes left in the group hold no points and the next command passes.
func TestQuotaIdleRestReleasesPoints(t *testing.T) {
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
		waitFor(t, "points rendus après la fin du shell", func() bool {
			s := q.e.SchedForTest()
			return s.Used == 0 && len(s.Running) == 0
		})
		ok.Store(true)
		if h.hook("true #w8") != "" {
			nextPassed.Store(true)
		}
		q.holdGroup(sliceOf(sp), tok, false, nil)
	})
	q.e.SetRestPollForTest(100 * time.Millisecond)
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

// A command started with run_in_background is refused: not run, not queued, not measured, and the agent goes on.
func TestRunInBackgroundIsRefused(t *testing.T) {
	t.Parallel()
	witness := filepath.Join(t.TempDir(), "temoin")
	var once, played atomic.Bool
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		full := h.run("sleep 0.5 #w9") // a queued command would wait here
		if full == nil {
			return
		}
		defer full.Wait()
		waitFor(t, "première commande démarrée", func() bool { return b.e.PendingMeasuresForTest() == 0 })
		before, pending := b.e.SchedForTest(), b.e.PendingMeasuresForTest()
		for _, command := range []string{"touch " + witness + " #w3", "touch " + witness} {
			start := time.Now()
			d, out := cli(t, h.sock, h.mark, h.self, command, true)
			if d.Permission != "deny" || d.Updated.Command != "" || time.Since(start) > 3*time.Second {
				t.Errorf("%q : %q après %s", command, out, time.Since(start))
			}
			for _, want := range []string{"non exécutée", "`run_in_background`", "au premier plan", "attend sa fin", "`&`", "serveur"} {
				if !strings.Contains(d.Reason, want) {
					t.Errorf("%q absent de %q", want, d.Reason)
				}
			}
		}
		after := b.e.SchedForTest()
		if after.Used != before.Used || len(after.Queue) != 0 || len(after.Running) != len(before.Running) || b.e.PendingMeasuresForTest() != pending {
			t.Errorf("le refus a touché la file : %+v", after)
		}
		played.Store(true)
	})
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
	if _, err := os.Stat(witness); !os.IsNotExist(err) {
		t.Errorf("une commande refusée a été exécutée : %v", err)
	}
	runs, _ := b.s.RunsByTicket(tk.ID)
	if len(runs) < 2 || runs[0].Status != "done" {
		t.Fatalf("le ticket n'avance pas après un refus : %+v", runs)
	}
	if got := waitMeasures(t, b.s, runs[0].ID, 1); len(got) != 1 || got[0].Command != "sleep 0.5 #w9" {
		t.Errorf("mesures : %+v", got)
	}
}

// run_in_background set to false, or absent, refuses nothing; an unknown run refuses nothing either.
func TestForegroundIsNotRefused(t *testing.T) {
	t.Parallel()
	var once, played atomic.Bool
	b := scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if once.Swap(true) {
			return
		}
		if d, out := cli(t, h.sock, h.mark, h.self, "true #w3", false); d.Permission != "allow" {
			t.Errorf("false : %q", out)
		}
		if h.hook("true #w2") == "" {
			t.Error("champ absent : pas de jeton")
		}
		if _, out := cli(t, h.sock, "inconnu-9", h.self, "true", true); out != "" {
			t.Errorf("exécution inconnue : %q", out)
		}
		played.Store(true)
	})
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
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
				// An idle server gives its points back at the first reading after the end of its shell.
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
	q.e.SetRestPollForTest(100 * time.Millisecond)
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
