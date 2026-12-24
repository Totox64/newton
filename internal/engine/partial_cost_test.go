package engine_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
)

const (
	cutMessage = `{"type":"assistant","message":{"id":"a","usage":{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":300,"cache_creation_input_tokens":40}}}`
	cutResult  = `{"type":"result","is_error":false,"result":"ok","session_id":"s","total_cost_usd":0.35,"usage":{"input_tokens":1,"output_tokens":2}}`
)

var cuts = map[string]struct {
	lines []string
	kind  string
	cost  float64
	in    int64
}{
	"before any result": {[]string{cutMessage}, store.CostUnknown, 0, 10},
	"after a result":    {[]string{cutResult, cutMessage}, store.CostMinimum, 0.35, 11},
}

// cutBench returns a bench whose engine runs a real CLI script: it writes the lines, touches marker, then waits.
func cutBench(t *testing.T, timeout time.Duration, lines []string) (b *bench, marker string) {
	t.Helper()
	b = newBench(t)
	dir := t.TempDir()
	marker = filepath.Join(dir, "written")
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\ncat <<'FIN'\n" + strings.Join(lines, "\n") + "\nFIN\ntouch " + marker + "\nsleep 30\n"
	// ForkLock: a process forked meanwhile by a parallel test would keep the file open ("text file busy").
	syscall.ForkLock.RLock()
	err := os.WriteFile(bin, []byte(script), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	d := b.deps()
	d.ClaudeBin = bin
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		sp.Timeout = timeout
		return runner.Run(ctx, sp)
	}
	b.e = engine.New(d)
	return b, marker
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	for range 1000 {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("le CLI n'a rien écrit")
}

func checkCut(t *testing.T, r store.Run, status, errPart, kind string, cost float64, in int64) {
	t.Helper()
	if r.Status != status || !strings.Contains(r.Error, errPart) || (errPart == "" && r.Error != "") ||
		r.CostKind != kind || r.CostUSD != cost || r.InputTokens != in {
		t.Errorf("%+v", r)
	}
}

func lastRunOf(t *testing.T, b *bench, ticket int64) store.Run {
	t.Helper()
	r, ok, err := b.s.LastRun(ticket)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	return r
}

func TestTicketRunTimeoutKeepsConsumption(t *testing.T) {
	t.Parallel()
	for name, c := range cuts {
		t.Run(name, func(t *testing.T) {
			b, _ := cutBench(t, time.Second, c.lines)
			tk := b.ticket(t, "feature", "A")
			b.drain()
			checkCut(t, lastRunOf(t, b, tk.ID), "failed", "durée maximale", c.kind, c.cost, c.in)
		})
	}
}

func TestProjectRunTimeoutKeepsConsumption(t *testing.T) {
	t.Parallel()
	for name, c := range cuts {
		t.Run(name, func(t *testing.T) {
			b, _ := cutBench(t, time.Second, c.lines)
			b.s.SetLaunch(1, "", "", "") // the scout has to run
			b.drain()
			runs, err := b.s.RunsByProject(1)
			if err != nil || len(runs) == 0 {
				t.Fatal(runs, err)
			}
			checkCut(t, runs[0], "failed", "durée maximale", c.kind, c.cost, c.in)
		})
	}
}

func TestStoppedOrCanceledRunKeepsConsumption(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(t *testing.T, b *bench, ticket int64, shutdown context.CancelFunc){
		"Newton stops": func(_ *testing.T, _ *bench, _ int64, shutdown context.CancelFunc) { shutdown() },
		"ticket canceled": func(t *testing.T, b *bench, ticket int64, _ context.CancelFunc) {
			if err := b.e.Cancel(context.Background(), ticket); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, marker := cutBench(t, time.Minute, []string{cutMessage})
			tk := b.ticket(t, "feature", "A")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			b.e.Tick(ctx)
			waitFile(t, marker)
			stop(t, b, tk.ID, cancel)
			b.e.Wait()
			checkCut(t, lastRunOf(t, b, tk.ID), "interrupted", "", store.CostUnknown, 0, 10)
		})
	}
}

// Nothing was launched: the cost is known to be zero.
func TestRunNotLaunchedCostsNothing(t *testing.T) {
	t.Parallel()
	b, _ := cutBench(t, time.Second, nil)
	d := b.deps()
	d.ClaudeBin = filepath.Join(t.TempDir(), "absent")
	d.Run = runner.Run
	b.e = engine.New(d)
	tk := b.ticket(t, "feature", "A")
	b.drain()
	checkCut(t, lastRunOf(t, b, tk.ID), "failed", "lancement du CLI", "", 0, 0)
}
