package engine_test

import (
	"context"
	"fmt"
	"os/exec"
	"testing"

	"newton/internal/runner"
	"newton/internal/store"
)

// gated rend un banc de trois projets et neuf tickets, dont les agents restent en cours : un envoi sur gate en
// laisse finir un. Fermer la porte (stop) les laisse tous finir.
func gated(t *testing.T) (b *bench, gate chan struct{}) {
	t.Helper()
	gate = make(chan struct{})
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		select {
		case <-gate:
		case <-ctx.Done():
		}
	})
	b.project(t, "second")
	b.project(t, "troisieme")
	for p := int64(1); p <= 3; p++ {
		for i := range 3 {
			b.ticketOf(t, p, fmt.Sprintf("T%d%d", p, i))
		}
	}
	// Enregistré après les nettoyages de newBench, donc exécuté avant eux.
	t.Cleanup(func() { close(gate); b.e.Wait() })
	return b, gate
}

func (b *bench) maxAgents(t *testing.T, n int) {
	t.Helper()
	if err := b.s.SetMaxAgents(n); err != nil {
		t.Fatal(err)
	}
}

func (b *bench) tick(t *testing.T, want int) {
	t.Helper()
	if n := b.e.Tick(context.Background()); n != want {
		t.Fatalf("%d agents lancés, attendu %d", n, want)
	}
}

// gatedOne est gated avec un seul projet et n tickets prêts au Backlog.
func gatedOne(t *testing.T, n int) (b *bench, gate chan struct{}) {
	t.Helper()
	gate = make(chan struct{})
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		select {
		case <-gate:
		case <-ctx.Done():
		}
	})
	for i := range n {
		b.ticket(t, "feature", fmt.Sprint("T", i))
	}
	t.Cleanup(func() { close(gate); b.e.Wait() })
	return b, gate
}

// Un seul projet : quand un des 5 agents se termine, un autre démarre au tour suivant.
func TestSingleProjectRefillsFreedAgent(t *testing.T) {
	t.Parallel()
	b, gate := gatedOne(t, 6)
	b.tick(t, 5)
	b.tick(t, 0)
	gate <- struct{}{}
	waitFor(t, "fin d'un agent", func() bool { return b.e.SchedForTest().Agents == 4 })
	b.tick(t, 1)
}

// Aucun autre plafond par projet : la limite réglée à 8 donne 8 agents sur un seul projet.
func TestSingleProjectFollowsRaisedAgentLimit(t *testing.T) {
	t.Parallel()
	b, _ := gatedOne(t, 8)
	b.maxAgents(t, 8)
	b.tick(t, 8)
}

// Des tickets qui attendent l'utilisateur ne retiennent pas le Backlog de leur projet.
func TestTicketsWaitingForUserDoNotHoldBacklog(t *testing.T) {
	t.Parallel()
	b, _ := gatedOne(t, 11)
	all, err := b.s.ActiveTickets()
	if err != nil {
		t.Fatal(err)
	}
	for i, tk := range all[:5] {
		state := []string{"question", "validation"}[i%2]
		if _, err := b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State = "specification", state }); err != nil {
			t.Fatal(err)
		}
	}
	b.tick(t, 5)
}

// Critère 1 : un agent en cours n'occupe aucun point.
func TestRunningAgentsTakeNoPoints(t *testing.T) {
	t.Parallel()
	b, _ := gated(t)
	b.tick(t, 5)
	if s := b.e.SchedForTest(); s.Agents != 5 || s.MaxAgents != 5 || s.Used != 0 || s.Free != 10 {
		t.Fatalf("%+v", s)
	}
}

// Critères 3 et 5 : deux commandes de poids 5 passent ensemble, et un agent démarre avec 10 points utilisés.
func TestAgentStartsWithAllPointsTaken(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		var cmd *exec.Cmd
		if ticketOfSpec(sp) <= 2 {
			cmd = h.run("sleep 30 #w5")
		}
		select {
		case <-gate:
		case <-ctx.Done():
		}
		if cmd != nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})
	t.Cleanup(func() { close(gate); b.e.Wait() })
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.tick(t, 2)
	waitFor(t, "10 points utilisés", func() bool { s := b.e.SchedForTest(); return s.Used == 10 && len(s.Running) == 2 })
	b.ticket(t, "feature", "C")
	b.tick(t, 1)
}

// Critères 6 et 11 : la limite réglée est tenue, et une hausse s'applique au tour suivant.
func TestAgentLimitSettingAppliesAtNextTick(t *testing.T) {
	t.Parallel()
	b, _ := gated(t)
	b.maxAgents(t, 2)
	b.tick(t, 2)
	b.tick(t, 0)
	b.maxAgents(t, 4)
	b.tick(t, 2)
	b.tick(t, 0)
	if s := b.e.SchedForTest(); s.Agents != 4 || s.MaxAgents != 4 {
		t.Fatalf("%+v", s)
	}
}

// Critère 12 : une baisse n'arrête personne et aucun agent ne démarre avant de repasser sous la limite.
func TestLoweredAgentLimitStopsNobody(t *testing.T) {
	t.Parallel()
	b, gate := gated(t)
	b.maxAgents(t, 4)
	b.tick(t, 4)
	b.maxAgents(t, 1)
	b.tick(t, 0)
	if s := b.e.SchedForTest(); s.Agents != 4 || s.MaxAgents != 1 {
		t.Fatalf("%+v", s)
	}
	for left := 3; left >= 1; left-- {
		gate <- struct{}{}
		waitFor(t, "fin d'un agent", func() bool { return b.e.SchedForTest().Agents == left })
		b.tick(t, 0)
	}
	gate <- struct{}{}
	waitFor(t, "fin du dernier agent", func() bool { return b.e.SchedForTest().Agents == 0 })
	b.tick(t, 1)
}

// Critère 6 : l'Éclaireur et l'Auditeur comptent dans la limite réglée.
func TestAgentLimitCountsScoutAndAudit(t *testing.T) {
	t.Parallel()
	b := auditBench(t)
	b.happy()
	b.f.set("auditeur", audited())
	second := b.project(t, "second")
	b.s.SetLaunch(second.ID, "", "", "")
	b.s.ResetLaunch(second.ID)
	b.ticket(t, "feature", "a")
	b.start(t)
	b.maxAgents(t, 2)
	release := b.f.hold()
	t.Cleanup(func() { release(); b.e.Wait() })
	b.tick(t, 2)
	b.tick(t, 0)
	waitCalls(t, b.f, 2)
	if len(b.f.callsOf("eclaireur")) != 1 || len(b.f.callsOf("auditeur")) != 1 {
		t.Fatalf("%d éclaireurs, %d auditeurs", len(b.f.callsOf("eclaireur")), len(b.f.callsOf("auditeur")))
	}
}
