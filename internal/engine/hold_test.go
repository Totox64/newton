package engine_test

import (
	"context"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
)

func TestHeldLaunchesNothingAndTakesNothing(t *testing.T) {
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	b.e.Hold(true)
	if n := b.e.Tick(context.Background()); n != 0 || len(b.f.all()) != 0 {
		t.Fatal("ticket lancé", n)
	}
	if got := b.get(t, tk.ID); got.State != tk.State || got.Step != tk.Step {
		t.Fatalf("ticket modifié : %+v", got)
	}

	// The Scout is held too.
	b.s.SetLaunch(1, "", "", "")
	if n := b.e.Tick(context.Background()); n != 0 || len(b.f.all()) != 0 {
		t.Fatal("Éclaireur lancé", n)
	}
	if p, _ := b.s.Project(1); p.LaunchState != "" {
		t.Fatal(p.LaunchState)
	}
}

func TestHeldStartsNoRequestedAudit(t *testing.T) {
	b := auditBench(t)
	b.f.set("auditeur", audited())
	b.e.Hold(true)
	b.start(t) // the request is still accepted
	if n := b.e.Tick(context.Background()); n != 0 || len(b.f.all()) != 0 {
		t.Fatal("passe d'audit lancée", n)
	}
	if a := b.lastAudit(t); a.State != store.AuditIdle {
		t.Fatalf("%+v", a)
	}
}

func TestHeldCreatesNoAutomaticAudit(t *testing.T) {
	b := autoBench(t)
	b.e.Hold(true)
	b.drain()
	if _, ok, _ := b.s.LastAudit(1); ok {
		t.Fatal("audit automatique créé")
	}
	b.e.Hold(false)
	b.drain()
	if _, ok, _ := b.s.LastAudit(1); !ok {
		t.Fatal("audit automatique absent après la reprise")
	}
}

func TestHeldLetsAgentsFinish(t *testing.T) {
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	release := b.f.hold()
	b.e.Tick(context.Background())
	b.e.Hold(true)
	if a := b.e.Activity(); a != (engine.Activity{Agents: 1}) {
		t.Fatal(a)
	}
	release()
	b.e.Wait()
	if got := b.get(t, tk.ID); got.State == "running" || got.State == "failed" || len(b.f.all()) != 1 {
		t.Fatalf("%+v %d", got, len(b.f.all()))
	}
}

func TestHeldStillIntegrates(t *testing.T) {
	b := newBench(t)
	b.local = true
	b.ff.set(open("pass"))
	tk := b.toCI(t, "Filtre")
	calls := len(b.f.all())
	b.e.Hold(true)
	b.advance(30 * time.Second)
	if n := b.e.Tick(context.Background()); n != 1 {
		t.Fatal("intégration due non lancée", n)
	}
	b.e.Wait()
	if got := b.get(t, tk.ID); got.State == "ci" || len(b.f.all()) != calls {
		t.Fatalf("%+v", got)
	}
}

func TestReleaseWakesTheLoop(t *testing.T) {
	b := newBench(t)
	b.happy()
	b.e.Hold(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.e.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	b.ticket(t, "feature", "A")
	b.e.Wake()
	time.Sleep(200 * time.Millisecond)
	if len(b.f.all()) != 0 {
		t.Fatal("lancement pendant la retenue")
	}
	released := time.Now()
	b.e.Hold(false)
	waitFor(t, "lancement après la reprise", func() bool { return len(b.f.all()) > 0 })
	if d := time.Since(released); d > 3*time.Second {
		t.Fatal("la boucle n'a pas été réveillée", d)
	}
}
