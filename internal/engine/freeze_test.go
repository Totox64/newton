package engine_test

import (
	"context"
	"testing"

	"newton/internal/engine"
	"newton/internal/runner"
)

func refused(t *testing.T, b *bench, what string, want engine.Activity) {
	t.Helper()
	a, ok := b.e.Freeze()
	if ok || a != want {
		t.Fatalf("%s : gel %v, activité %+v, attendu %+v", what, ok, a, want)
	}
}

func TestFreezeWaitsForAgents(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.ticket(t, "feature", "A")
	release := b.f.hold()
	b.e.Tick(context.Background())
	refused(t, b, "agent en cours", engine.Activity{Agents: 1})
	release()
	b.e.Wait()
	if a, ok := b.e.Freeze(); !ok || !a.Calm() {
		t.Fatal("au calme, le gel doit réussir", a)
	}
}

func TestFreezeWaitsForScoutAndAudit(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetLaunch(1, "", "", "")
	release := b.f.hold()
	b.e.Tick(context.Background())
	refused(t, b, "Éclaireur", engine.Activity{Agents: 1})
	release()
	b.e.Wait()

	a := auditBench(t)
	a.f.set("auditeur", audited())
	a.start(t)
	release = a.f.hold()
	a.e.Tick(context.Background())
	refused(t, a, "passe d'audit", engine.Activity{Agents: 1})
	release()
	a.e.Wait()
}

func TestFreezeWaitsForQueuedCommand(t *testing.T) {
	t.Parallel()
	var b *bench
	var seen engine.Activity
	var ok bool
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 1 #w6")
			waitFor(t, "ticket 2 en file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
			seen, ok = b.e.Freeze()
			a.Wait()
		case 2:
			afterRunning(t, b, 1)
			if c := h.run("true #w5"); c != nil {
				c.Wait()
			}
		}
	})
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.drain()
	if ok || seen.Queued != 1 || seen.Agents == 0 {
		t.Fatalf("%v %+v", ok, seen)
	}
}

func TestFreezeWaitsForIntegration(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.ff.set(open("pass"))
	b.toCI(t, "Filtre")
	b.ff.blockPR, b.ff.blockCh = 1, make(chan struct{})
	b.advance(30e9)
	b.e.Tick(context.Background())
	refused(t, b, "intégration", engine.Activity{Integrations: 1})
	close(b.ff.blockCh)
	b.e.Wait()
}

func TestNothingStartsOnceFrozen(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	if _, ok := b.e.Freeze(); !ok {
		t.Fatal("gel refusé")
	}
	b.ticket(t, "feature", "A")
	if n := b.e.Tick(context.Background()); n != 0 || len(b.f.all()) != 0 {
		t.Fatal("lancement après le gel", n)
	}
	b.e.Thaw()
	if n := b.e.Tick(context.Background()); n != 1 {
		t.Fatal("rien ne repart après le dégel", n)
	}
	b.e.Wait()
}

func TestMergedOnlyForNewton(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	for _, newton := range []bool{true, false} {
		b := newBench(t)
		b.local = true
		merged := 0
		d := b.deps()
		d.Merged = func() { merged++ }
		b.e = engine.New(d)
		if err := b.s.SetNewton(1, newton); err != nil {
			t.Fatal(err)
		}
		b.ff.set(open("pass"))
		b.toCI(t, "Filtre")
		b.poll()
		if want := map[bool]int{true: 1}[newton]; merged != want {
			t.Fatal(newton, merged)
		}
	}
}
