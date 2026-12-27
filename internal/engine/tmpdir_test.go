package engine_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
)

// tmpBench is a bench whose agents get a private /tmp: its data is outside /tmp, and so is all an agent needs. Its
// runs write a file in their /tmp and record whether the one of the previous run was still there.
type tmpBench struct {
	*bench
	mu     sync.Mutex
	found  []bool        // for each run: its /tmp held the file of an earlier run
	log    *bytes.Buffer // engine errors
	during func(runner.Spec)
}

// outsideTmp creates a directory outside /tmp, removed at the end of the test.
func outsideTmp(t *testing.T, base, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp(base, prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { runner.RemoveTmp(dir) })
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(abs, "/tmp/") {
		t.Skip("le dépôt est sous /tmp")
	}
	return abs
}

func newTmpBench(t *testing.T) *tmpBench {
	t.Helper()
	data := outsideTmp(t, ".", "tmp-test-")
	probe := filepath.Join(data, "essai")
	if err := runner.PrepareTmp(probe); err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeTmp(probe); err != nil {
		t.Skipf("/tmp privé impossible sur cette machine : %v", err)
	}
	os.Remove(probe)
	// Sockets need a short path: XDG_RUNTIME_DIR is one, and is not under /tmp.
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = "."
	}
	b := &tmpBench{bench: newBenchIn(t, data, outsideTmp(t, base, "nt")), log: &bytes.Buffer{}}
	b.restart()
	return b
}

// restart builds a new engine on the same data, as a restart of Newton does.
func (b *tmpBench) restart() {
	d := b.deps()
	d.Self = "/chemin/de/newton" // the test binary, the default, is under /tmp
	d.NoAutoAudit = true
	d.Log = slog.New(slog.NewTextHandler(lockedWriter{b}, nil))
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		if sp.TmpDir != "" {
			file := filepath.Join(sp.TmpDir, "trace")
			_, err := os.Stat(file)
			b.mu.Lock()
			b.found = append(b.found, err == nil)
			b.mu.Unlock()
			os.WriteFile(file, []byte("x"), 0o600)
		}
		if b.during != nil {
			b.during(sp)
		}
		return b.f.run(ctx, sp)
	}
	b.e = engine.New(d)
}

type lockedWriter struct{ b *tmpBench }

func (w lockedWriter) Write(p []byte) (int, error) {
	w.b.mu.Lock()
	defer w.b.mu.Unlock()
	return w.b.log.Write(p)
}

func (b *tmpBench) tmp(name string) string { return filepath.Join(b.data, "tmp", name) }

func (b *tmpBench) wantTmp(t *testing.T, name string, exists bool) {
	t.Helper()
	if _, err := os.Stat(b.tmp(name)); (err == nil) != exists {
		t.Errorf("%s : présent=%v, attendu %v (%v)", name, err == nil, exists, err)
	}
}

func (b *tmpBench) wantFound(t *testing.T, want ...bool) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if !slices.Equal(b.found, want) {
		t.Errorf("fichiers retrouvés : %v, attendu %v", b.found, want)
	}
}

// waitCalls waits until n agents have been launched.
func (b *tmpBench) waitCalls(t *testing.T, n int) {
	t.Helper()
	for i := 0; len(b.f.all()) < n; i++ {
		if i == 500 {
			t.Fatal("aucun agent lancé")
		}
		sleepShort()
	}
}

func TestTmpRemovedAfterSuccess(t *testing.T) {
	t.Parallel()
	b := newTmpBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 1 || c[0].TmpDir != b.tmp("t"+strconv.FormatInt(tk.ID, 10)) {
		t.Fatalf("%+v", c)
	}
	b.wantTmp(t, "t1", false)
}

// Each attempt starts from an empty /tmp.
func TestTmpRemovedAfterFailure(t *testing.T) {
	t.Parallel()
	b := newTmpBench(t)
	b.f.set("analyste", runner.Result{IsError: true, Text: "raté"})
	b.ticket(t, "feature", "A")
	b.drain()
	b.wantFound(t, false, false)
	b.wantTmp(t, "t1", false)
}

func TestTmpKeptForQuotaResume(t *testing.T) {
	t.Parallel()
	b := newTmpBench(t)
	b.happy()
	reset := b.clock().Add(time.Hour).Unix()
	b.f.set("analyste",
		runner.Result{IsError: true, SessionID: "s-quota", Text: "limit", Quota: &runner.Quota{Status: "rejected", ResetsAt: reset}},
		out(""))
	b.ticket(t, "feature", "A")
	b.drain()
	b.wantTmp(t, "t1", true)
	b.advance(2 * time.Hour)
	b.drain()
	b.wantFound(t, false, true, false) // the Analyst resumes on its files, the Architect starts empty
	b.wantTmp(t, "t1", false)
}

func TestTmpKeptForAnswerAndRemovedOnCancel(t *testing.T) {
	t.Parallel()
	b := newTmpBench(t)
	b.happy()
	tk, other := b.ticket(t, "feature", "A"), b.ticket(t, "feature", "B")
	b.f.set("analyste", question("s1", "quoi ?"), question("s2", "quoi ?"), out(""))
	b.drain()
	b.wantTmp(t, "t1", true)
	b.wantTmp(t, "t2", true)
	if err := b.e.Cancel(context.Background(), other.ID); err != nil {
		t.Fatal(err)
	}
	b.wantTmp(t, "t2", false)
	b.wantTmp(t, "t1", true)
	if err := b.e.Answer(tk.ID, "oui"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	b.wantFound(t, false, false, true, false)
	b.wantTmp(t, "t1", false)
}

func TestTmpKeptAcrossNewtonStop(t *testing.T) {
	t.Parallel()
	b := newTmpBench(t)
	b.happy()
	b.ticket(t, "feature", "A")
	b.f.hold()
	ctx, stop := context.WithCancel(context.Background())
	b.e.Tick(ctx)
	b.waitCalls(t, 1)
	stop()
	b.e.Wait()
	b.wantTmp(t, "t1", true)
	b.f.mu.Lock()
	b.f.block = nil
	b.f.mu.Unlock()
	b.restart()
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	b.wantTmp(t, "t1", true)
	b.drain()
	b.wantFound(t, false, true, false)
	b.wantTmp(t, "t1", false)
}

func TestTmpRemovedWhenRunningTicketCancelled(t *testing.T) {
	t.Parallel()
	b := newTmpBench(t)
	tk := b.ticket(t, "feature", "A")
	b.f.hold()
	b.e.Tick(context.Background())
	b.waitCalls(t, 1)
	if err := b.e.Cancel(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	b.e.Wait()
	b.wantTmp(t, "t1", false)
}

func TestTmpOfAnotherAgentUntouched(t *testing.T) {
	t.Parallel()
	b := newTmpBench(t)
	b.happy()
	entered, release := make(chan struct{}), make(chan struct{})
	b.during = func(sp runner.Spec) {
		if strings.HasSuffix(sp.TmpDir, "t2") {
			close(entered)
			<-release
		}
	}
	first := b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.e.Tick(context.Background())
	<-entered
	for i := 0; ; i++ {
		// The files go before the ticket leaves "running".
		got, _ := b.s.Ticket(first.ID)
		if runs, _ := b.s.RunsByTicket(first.ID); len(runs) == 1 && got.State != "running" {
			break
		}
		if i == 500 {
			t.Fatal("le premier ticket ne finit pas")
		}
		sleepShort()
	}
	b.wantTmp(t, "t1", false)
	b.wantTmp(t, "t2/trace", true)
	close(release)
	b.e.Wait()
	b.wantTmp(t, "t2", false)
}

func TestTmpOfProjectRunsRemoved(t *testing.T) {
	t.Parallel()
	b := newTmpBench(t)
	if err := b.s.SetNewton(1, true); err != nil {
		t.Fatal(err)
	}
	b.f.set("eclaireur", out(""))
	b.f.set("auditeur", audited())
	b.s.SetLaunch(1, "", "", "")
	b.drain()
	b.start(t)
	b.drain()
	for _, agent := range []string{"eclaireur", "auditeur"} {
		calls := b.f.callsOf(agent)
		if len(calls) == 0 {
			t.Fatal(agent, "pas lancé")
		}
		for _, c := range calls {
			if !strings.HasPrefix(c.TmpDir, b.tmp("p")) {
				t.Errorf("%s : %q", agent, c.TmpDir)
			}
		}
	}
	if left, err := os.ReadDir(b.tmp("")); err != nil || len(left) != 0 {
		t.Error(left, err)
	}
}

func TestTmpRemovalFailureIsLogged(t *testing.T) {
	t.Parallel()
	b := newTmpBench(t)
	b.happy()
	// A file in place of the directory of the /tmp makes the removal fail, whatever the rights of the tests.
	var once sync.Once
	b.during = func(runner.Spec) {
		once.Do(func() {
			os.Rename(b.tmp(""), b.tmp("")+".ailleurs")
			os.WriteFile(b.tmp(""), nil, 0o600)
		})
	}
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "validation" || got.Error != "" {
		t.Fatalf("%+v", got)
	}
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 2 || runs[0].Status != "done" || runs[1].Status != "done" {
		t.Fatalf("%+v", runs)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !strings.Contains(b.log.String(), "suppression des fichiers temporaires") {
		t.Error(b.log.String())
	}
}

// With its data under /tmp, an agent with a private /tmp would not see its own worktree.
func TestNoPrivateTmpWithDataUnderTmp(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.ticket(t, "feature", "A")
	b.drain()
	if c := b.f.callsOf("analyste"); len(c) != 1 || c[0].TmpDir != "" {
		t.Fatalf("%+v", c)
	}
}

// After a brutal stop, Recover stops what still runs on an agent's /tmp and deletes what no run will resume.
func TestRecoverCleansTmp(t *testing.T) {
	t.Parallel()
	b := newTmpBench(t)
	kept := b.ticket(t, "feature", "A")
	run, err := b.s.StartRun(kept.ID, 1, "analyste", "fable")
	if err != nil {
		t.Fatal(err)
	}
	// The ticket and its run are left "running", as a killed Newton leaves them.
	if _, err := b.s.UpdateTicket(kept.ID, func(x *store.Ticket) { x.Step, x.Agent, x.State = "spec", "analyste", "running" }); err != nil {
		t.Fatal(run, err)
	}
	for _, name := range []string{"t1", "t999", "p5"} {
		if err := runner.PrepareTmp(b.tmp(name)); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(b.data, "autre")
	os.WriteFile(outside, []byte("x"), 0o600)
	orphan := exec.Command("unshare", "--user", "--map-current-user", "--keep-caps", "--mount",
		"sh", "-c", `mount --bind "$1" /tmp && echo ok && exec setsid sleep 300`, "sh", b.tmp("t1"))
	stdout, _ := orphan.StdoutPipe()
	if err := orphan.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { orphan.Process.Kill(); <-done })
	if _, err := stdout.Read(make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	go func() { orphan.Wait(); close(done) }()
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("le processus orphelin tourne encore")
	}
	b.wantTmp(t, "t1", true)
	b.wantTmp(t, "t999", false)
	b.wantTmp(t, "p5", false)
	if _, err := os.Stat(outside); err != nil {
		t.Error(err)
	}
}
