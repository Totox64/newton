package engine_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"newton/internal/runner"
)

// playOnce est scripted où seul le premier agent lancé joue le script.
func playOnce(t *testing.T, script func(b *bench, sp runner.Spec, h hooker)) *bench {
	t.Helper()
	var once atomic.Bool
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if !once.Swap(true) {
			script(b, sp, h)
		}
	})
	return b
}

// Critères 1, 2, 18 : les points d'une commande admise et jamais démarrée reviennent, l'agent tournant toujours, et la
// commande en file passe sans autre événement.
func TestNeverStartedCommandReturnsPoints(t *testing.T) {
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		admitted := time.Now()
		if h.hook("jq . #w1") == "" { // refusée par le CLI : jamais démarrée
			return
		}
		passed := make(chan string, 1)
		go func() { passed <- h.hook("true #w9") }() // 1 + 1 + 9 = 11
		select {
		case upd := <-passed:
			if upd == "" || time.Since(admitted) < 300*time.Millisecond {
				t.Errorf("passée %q après %s", upd, time.Since(admitted))
			}
		case <-time.After(10 * time.Second):
			t.Error("la commande en file n'a pas passé")
			return
		}
		s := b.e.SchedForTest()
		if s.Used != 10 || len(s.Running) != 1 || s.Running[0].Weight != 9 {
			t.Errorf("état : %+v", s)
		}
		played.Store(true)
	})
	b.e.SetStartGraceForTest(400 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}

// Critère 4 : de deux commandes admises en parallèle, seuls les points de celle qui ne démarre pas sont rendus.
func TestOnlyNeverStartedParallelCommandReturnsPoints(t *testing.T) {
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		upd := h.hook("sleep 2 #w3")
		if upd == "" || h.hook("jq . #w2") == "" {
			return
		}
		done := make(chan struct{})
		go func() { defer close(done); runShell(t, upd) }()
		defer func() { <-done }()
		time.Sleep(900 * time.Millisecond)
		s := b.e.SchedForTest()
		if s.Used != 4 || len(s.Running) != 1 || s.Running[0].Command != "sleep 2 #w3" {
			t.Errorf("état : %+v", s)
		}
		played.Store(true)
	})
	b.e.SetStartGraceForTest(400 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}

// Critères 3, 5 : une commande démarrée après la restitution de ses points est de nouveau comptée, même au-delà de la
// capacité, et mesurée.
func TestLateStartIsCountedAgain(t *testing.T) {
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		late := h.hook("sleep 0.5 #w9")
		if late == "" {
			return
		}
		waitFor(t, "points rendus", func() bool { return len(b.e.SchedForTest().Running) == 0 })
		other := h.run("sleep 1.5 #w8") // 1 + 8
		if other == nil {
			return
		}
		done := make(chan struct{})
		go func() { defer close(done); runShell(t, late) }()
		defer func() { <-done; other.Wait() }()
		waitFor(t, "commande tardive recomptée", func() bool {
			s := b.e.SchedForTest()
			return len(s.Running) == 2 && s.Used == 18 && s.Over
		})
		// Démarrée : elle garde ses points au-delà du délai.
		time.Sleep(300 * time.Millisecond)
		if s := b.e.SchedForTest(); len(s.Running) != 2 {
			t.Errorf("état : %+v", s)
		}
		played.Store(true)
	})
	b.e.SetStartGraceForTest(200 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
	runs, _ := b.s.RunsByTicket(1)
	for _, m := range waitMeasures(t, b.s, runs[0].ID, 2) {
		if m.Weight == nil || (*m.Weight != 9 && *m.Weight != 8) {
			t.Errorf("mesure : %+v", m)
		}
	}
}

// Critère 3 : une commande démarrée normalement garde ses points au-delà du délai de démarrage.
func TestStartedCommandKeepsPoints(t *testing.T) {
	var played atomic.Bool
	b := playOnce(t, func(b *bench, sp runner.Spec, h hooker) {
		c := h.run("sleep 1 #w3")
		if c == nil {
			return
		}
		defer c.Wait()
		time.Sleep(600 * time.Millisecond)
		if s := b.e.SchedForTest(); len(s.Running) != 1 || s.Used != 4 {
			t.Errorf("état : %+v", s)
		}
		played.Store(true)
	})
	b.e.SetStartGraceForTest(200 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.drain()
	if !played.Load() {
		t.Fatal("scénario non joué")
	}
}
