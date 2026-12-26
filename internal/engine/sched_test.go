package engine_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/measure"
	"newton/internal/runner"
	"newton/internal/store"
)

// hooker joue ce que fait le CLI d'un agent : appeler le hook (qui peut attendre), puis lancer la commande réécrite.
type hooker struct {
	t                *testing.T
	sock, mark, self string
}

// hook rend la commande réécrite par Newton, ou "" si le hook n'a rien rendu.
func (h hooker) hook(command string) string {
	in, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": command}})
	var out bytes.Buffer
	measure.Hook(bytes.NewReader(in), &out, h.sock, []string{"NEWTON_RUN=" + h.mark}, h.self)
	if out.Len() == 0 {
		return ""
	}
	var o struct {
		H struct {
			Updated struct{ Command string } `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &o); err != nil {
		h.t.Error(err)
	}
	return o.H.Updated.Command
}

// hookCtx est hook, mais la connexion est fermée quand ctx est annulé : c'est ce qui arrive au hook d'un CLI tué.
func (h hooker) hookCtx(ctx context.Context, command string) string {
	c, err := net.Dial("unix", h.sock)
	if err != nil {
		h.t.Error(err)
		return ""
	}
	defer c.Close()
	b, _ := json.Marshal(measure.Request{Op: "hook", Marker: h.mark, Command: command})
	c.Write(append(b, '\n'))
	lines := make(chan measure.Response, 2)
	go func() {
		r := bufio.NewReader(c)
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				close(lines)
				return
			}
			var resp measure.Response
			json.Unmarshal(line, &resp)
			lines <- resp
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ""
		case resp, ok := <-lines:
			if !ok {
				return ""
			}
			if !resp.Wait {
				if resp.Token == "" {
					return ""
				}
				return measure.Prefix(h.self, h.sock, resp.Token) + command
			}
		}
	}
}

// run passe par le hook puis démarre la commande ; rend nil si le hook n'a rien rendu.
func (h hooker) run(command string) *exec.Cmd {
	upd := h.hook(command)
	if upd == "" {
		return nil
	}
	c := exec.Command("sh", "-c", upd)
	if err := c.Start(); err != nil {
		h.t.Error(err)
	}
	h.t.Cleanup(func() { c.Process.Kill() })
	return c
}

var weightTag = regexp.MustCompile(`#w(\d)$`)

func weightOf(command string, _ int64) int {
	if m := weightTag.FindStringSubmatch(command); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

func ticketOfSpec(sp runner.Spec) int64 {
	for _, kv := range sp.Env {
		if v, ok := strings.CutPrefix(kv, "NEWTON_TICKET="); ok {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}

// scripted rend un banc dont les agents jouent script(sp, h), puis rendent leur résultat habituel.
func scripted(t *testing.T, script func(ctx context.Context, sp runner.Spec, h hooker)) *bench {
	t.Helper()
	b := newBench(t)
	self := newton(t)
	d := b.deps()
	d.Self = self
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		script(ctx, sp, hooker{t: t, sock: filepath.Join(b.runDir, "hook.sock"), mark: sp.Mark, self: self})
		return b.f.run(ctx, sp)
	}
	b.e = engine.New(d)
	b.e.SetWeighForTest(weightOf)
	t.Cleanup(b.e.CloseMeasureForTest)
	b.happy()
	return b
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("délai dépassé :", what)
}

// afterRunning attend qu'une commande pesée de plus tourne : la commande d'un autre ticket vient toujours après.
func afterRunning(t *testing.T, b *bench, n int) {
	t.Helper()
	waitFor(t, "commande en cours", func() bool { return len(b.e.SchedForTest().Running) >= n })
}

// Critères 6, 7, 10, 21, 33 : une commande qui ne rentre pas attend, puis passe quand la place se libère ;
// le temps d'attente n'est pas dans sa durée mesurée.
func TestCommandWaitsThenPasses(t *testing.T) {
	t.Parallel()
	var aEnd, bPass atomic.Int64
	var queued atomic.Bool
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 1.2 #w6") // 4 points libres
			waitFor(t, "ticket 2 en file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
			q := b.e.SchedForTest().Queue[0]
			if q.TicketID != 2 || q.Weight != 5 || q.Command != "sleep 0.4 #w5" || q.Since.IsZero() {
				t.Errorf("file : %+v", q)
			}
			queued.Store(true)
			a.Wait()
			aEnd.Store(time.Now().UnixNano())
		case 2:
			afterRunning(t, b, 1)
			if c := h.run("sleep 0.4 #w5"); c != nil {
				bPass.Store(time.Now().UnixNano())
				c.Wait()
			}
		}
	})
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.drain()
	if !queued.Load() || bPass.Load() == 0 || aEnd.Load() == 0 {
		t.Fatalf("file %v, passage %d, fin %d", queued.Load(), bPass.Load(), aEnd.Load())
	}
	if bPass.Load() < aEnd.Load() {
		t.Error("la commande a passé avant que les points se libèrent")
	}
	runs, _ := b.s.RunsByTicket(2)
	got := waitMeasures(t, b.s, runs[0].ID, 1)
	if got[0].DurationMS < 350 || got[0].DurationMS > 1000 {
		t.Errorf("durée mesurée %d ms : l'attente est comptée", got[0].DurationMS)
	}
	waitFor(t, "points rendus", func() bool { s := b.e.SchedForTest(); return s.Used == 0 && len(s.Running) == 0 })
}

// Critères 18, 34 : 5 agents qui demandent chacun une commande de poids 5 les voient toutes passer, deux à la fois au plus.
func TestNoDeadlockFiveAgentsWeightFive(t *testing.T) {
	t.Parallel()
	var barrier sync.WaitGroup
	barrier.Add(5)
	var passed, overlap atomic.Int32
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		barrier.Done()
		barrier.Wait() // les 5 agents sont en cours avant la première commande
		if c := h.run("sleep 0.2 #w5"); c != nil {
			if n := len(b.e.SchedForTest().Running); n < 1 || n > 2 {
				overlap.Add(1)
			}
			passed.Add(1)
			c.Wait()
		}
	})
	b.project(t, "second")
	for i := 0; i < 3; i++ {
		b.ticketOf(t, 1, fmt.Sprintf("A%d", i))
	}
	for i := 0; i < 2; i++ {
		b.ticketOf(t, 2, fmt.Sprintf("B%d", i))
	}
	if n := b.e.Tick(context.Background()); n != 5 {
		t.Fatal("agents lancés :", n)
	}
	done := make(chan struct{})
	go func() { b.e.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("blocage mutuel")
	}
	if passed.Load() != 5 || overlap.Load() != 0 {
		t.Fatalf("passées : %d, chevauchements : %d", passed.Load(), overlap.Load())
	}
}

// Critère 5 : une commande non pesée passe tout de suite, même avec une file qui attend.
func TestUnweighedPassesWhileOthersWait(t *testing.T) {
	t.Parallel()
	var fast atomic.Bool
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 1 #w6")
			waitFor(t, "file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
			start := time.Now()
			if c := h.run("ls"); c != nil {
				c.Wait()
				fast.Store(time.Since(start) < 500*time.Millisecond && len(b.e.SchedForTest().Queue) == 1)
			}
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
	if !fast.Load() {
		t.Fatal("la commande non pesée a attendu")
	}
}

// Critère 13 : les points d'une commande tuée par un signal sont rendus.
func TestPointsReturnedAfterKill(t *testing.T) {
	t.Parallel()
	var b *bench
	var used atomic.Int32
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if c := h.run("kill -TERM $$ #w4"); c != nil {
			c.Wait()
			waitFor(t, "points rendus", func() bool { return b.e.SchedForTest().Used == 0 })
			used.Store(1)
		}
	})
	b.ticket(t, "feature", "A")
	b.drain()
	if used.Load() != 1 {
		t.Fatal("points non rendus")
	}
}

// Critère 14 : ticket annulé avec une commande en cours : les points sont rendus.
func TestPointsReturnedWhenTicketCanceled(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if h.run("sleep 30 #w5") != nil {
			close(started)
			<-ctx.Done()
		}
	})
	tk := b.ticket(t, "feature", "A")
	b.e.Tick(context.Background())
	<-started
	if s := b.e.SchedForTest(); s.Used != 5 || len(s.Running) != 1 {
		t.Fatalf("%+v", s)
	}
	if err := b.e.Cancel(context.Background(), tk.ID); err != nil {
		t.Fatal(err)
	}
	b.e.Wait()
	waitFor(t, "points rendus", func() bool { s := b.e.SchedForTest(); return s.Used == 0 && len(s.Running) == 0 })
}

// Critère 15 : un jeton rendu mais jamais démarré ne reste pas compté après la fin de l'exécution.
func TestTokenNeverStartedReleased(t *testing.T) {
	t.Parallel()
	var during atomic.Int32
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if h.hook("make #w5") != "" {
			during.Store(int32(b.e.SchedForTest().Used))
		}
	})
	b.ticket(t, "feature", "A")
	b.drain()
	if during.Load() != 5 {
		t.Fatalf("points pendant l'exécution : %d", during.Load())
	}
	if s := b.e.SchedForTest(); s.Used != 0 || len(s.Running) != 0 {
		t.Fatalf("%+v", s)
	}
}

// Critère 16 : une commande en attente dont le ticket est annulé sort de la file ; la suivante passe.
func TestQueuedCommandOfCanceledTicketLeavesQueue(t *testing.T) {
	t.Parallel()
	var xRan, yRan atomic.Bool
	var b *bench
	xDone := make(chan struct{})
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 1.5 #w6")
			waitFor(t, "deux en file", func() bool { return len(b.e.SchedForTest().Queue) == 2 })
			if err := b.e.Cancel(context.Background(), 2); err != nil {
				t.Error(err)
			}
			<-xDone
			a.Wait()
		case 2:
			afterRunning(t, b, 1)
			if h.hookCtx(ctx, "echo X #w5") != "" {
				xRan.Store(true)
			}
			close(xDone)
		case 3:
			afterRunning(t, b, 1)
			waitFor(t, "X en file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
			if c := h.run("echo Y #w5"); c != nil {
				yRan.Store(true)
				c.Wait()
			}
		}
	})
	// Ordre d'arrivée dans la file : le ticket 2 puis le 3 (le ticket 1 part d'abord).
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.ticket(t, "feature", "C")
	b.e.Tick(context.Background())
	b.e.Wait()
	if xRan.Load() || !yRan.Load() {
		t.Fatalf("X a passé : %v, Y a passé : %v", xRan.Load(), yRan.Load())
	}
}

// Critère 24 : une commande encore en attente à l'approche du délai passe de force, comptée et mesurée.
func TestForcedPassOverCapacity(t *testing.T) {
	t.Parallel()
	var over atomic.Bool
	var forced atomic.Bool
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 4 #w6")
			waitFor(t, "passage forcé", func() bool { return b.e.SchedForTest().Over })
			s := b.e.SchedForTest()
			over.Store(s.Used > 10 && s.Free == 0)
			for _, r := range s.Running {
				if r.Forced && r.TicketID == 2 {
					forced.Store(true)
				}
			}
			a.Wait()
		case 2:
			afterRunning(t, b, 1)
			if c := h.run("sleep 2.5 #w5"); c != nil {
				c.Wait()
			}
		}
	})
	b.e.SetForceAfterForTest(300 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.drain()
	if !over.Load() || !forced.Load() {
		t.Fatalf("dépassement : %v, forcé : %v", over.Load(), forced.Load())
	}
	runs, _ := b.s.RunsByTicket(2)
	waitMeasures(t, b.s, runs[0].ID, 1)
}

// Critère 20 : si Newton s'arrête pendant qu'une commande attend, le hook ne reste pas bloqué.
func TestCloseReleasesWaitingHook(t *testing.T) {
	t.Parallel()
	queued := make(chan struct{})
	var passed atomic.Bool
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch ticketOfSpec(sp) {
		case 1:
			h.run("sleep 5 #w6")
			<-ctx.Done()
		case 2:
			afterRunning(t, b, 1)
			go func() {
				waitFor(t, "file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
				close(queued)
			}()
			if h.hook("true #w5") != "" {
				passed.Store(true)
			}
		}
	})
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	ctx, cancel := context.WithCancel(context.Background())
	b.e.Tick(ctx)
	<-queued
	b.e.CloseMeasureForTest()
	waitFor(t, "hook libéré", func() bool { return len(b.e.SchedForTest().Queue) == 0 })
	cancel()
	b.e.Wait()
	if passed.Load() {
		t.Fatal("la commande ne devait pas recevoir de jeton")
	}
}

// Critère 19 : un moteur neuf repart sans commande comptée ni en attente.
func TestFreshEngineHasEmptySched(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	s := b.e.SchedForTest()
	if s.Used != 0 || s.Free != 10 || len(s.Running) != 0 || len(s.Queue) != 0 || s.Over {
		t.Fatalf("%+v", s)
	}
}

// Le temps d'attente cumulé d'une exécution est l'union des attentes : deux attentes qui se chevauchent comptent une fois.
func TestWaitedIsUnionOfIntervals(t *testing.T) {
	t.Parallel()
	var got atomic.Int64
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 1 #w7")
			a.Wait()
		case 2:
			afterRunning(t, b, 1)
			var wg sync.WaitGroup
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if c := h.run("true #w4"); c != nil {
						c.Wait()
					}
				}()
			}
			wg.Wait()
			got.Store(int64(b.e.WaitedForTest(sp.Mark)))
		}
	})
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.drain()
	if d := time.Duration(got.Load()); d < 700*time.Millisecond || d > 1600*time.Millisecond {
		t.Fatalf("attente cumulée : %s", d)
	}
}

// Étape 6 : Sched() montre la file et les commandes en cours, et sa version change à chaque événement.
func TestSchedStateAndVersion(t *testing.T) {
	t.Parallel()
	var ok atomic.Bool
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch ticketOfSpec(sp) {
		case 1:
			v0 := b.e.SchedForTest().Version
			a := h.run("sleep 0.8 #w7")
			s1 := b.e.SchedForTest()
			if len(s1.Running) != 1 {
				t.Errorf("en cours : %+v", s1.Running)
			}
			waitFor(t, "file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
			s2 := b.e.SchedForTest()
			if len(s1.Running) != 1 || s1.Running[0].TicketID != 1 || s1.Running[0].Weight != 7 || s1.Running[0].Command != "sleep 0.8 #w7" {
				t.Errorf("en cours : %+v", s1.Running)
			}
			q := s2.Queue[0]
			if q.TicketID != 2 || q.Weight != 4 || q.Command != "true #w4" || s2.Free != 3 || s2.Agents != 2 || s2.Used != 7 || s2.Capacity != 10 || s2.MaxAgents != 5 {
				t.Errorf("file : %+v, état : %+v", q, s2)
			}
			if !(s1.Version > v0 && s2.Version >= s1.Version) {
				t.Errorf("versions : %d %d %d", v0, s1.Version, s2.Version)
			}
			a.Wait()
			waitFor(t, "fin de commande", func() bool { return b.e.SchedForTest().Version > s2.Version })
			ok.Store(true)
		case 2:
			afterRunning(t, b, 1)
			if c := h.run("true #w4"); c != nil {
				c.Wait()
			}
		}
	})
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.drain()
	if !ok.Load() {
		t.Fatal("scénario incomplet")
	}
}

// Une commande non pesée a un poids de 0 et une attente de 0 ; une commande pesée qui passe tout de suite
// garde son vrai poids et une attente proche de 0.
func TestMeasureCarriesWeightAndWait(t *testing.T) {
	t.Parallel()
	b := scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		for _, c := range []string{"true", "true #w3"} {
			if cmd := h.run(c); cmd != nil {
				cmd.Wait()
			}
		}
	})
	b.ticket(t, "feature", "A")
	b.drain()
	runs, _ := b.s.RunsByTicket(1)
	got := waitMeasures(t, b.s, runs[0].ID, 2)
	byCmd := map[string]store.CommandMeasure{}
	for _, m := range got {
		byCmd[m.Command] = m
	}
	free, weighted := byCmd["true"], byCmd["true #w3"]
	if free.WaitMS == nil || *free.WaitMS != 0 || free.Weight == nil || *free.Weight != 0 {
		t.Fatalf("non pesée : %+v", free)
	}
	if weighted.WaitMS == nil || *weighted.WaitMS < 0 || *weighted.WaitMS > 1000 || weighted.Weight == nil || *weighted.Weight != 3 {
		t.Fatalf("pesée : %+v", weighted)
	}
}

// Une commande passée de force porte l'attente subie et laisse un événement sans son texte.
func TestForcedCommandWaitAndEvent(t *testing.T) {
	t.Parallel()
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 2 #w6")
			a.Wait()
		case 2:
			afterRunning(t, b, 1)
			if c := h.run("echo secret-de-commande #w5"); c != nil {
				c.Wait()
			}
		}
	})
	b.e.SetForceAfterForTest(300 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.drain()
	runs, _ := b.s.RunsByTicket(2)
	got := waitMeasures(t, b.s, runs[0].ID, 1)
	m := got[0]
	if m.WaitMS == nil || *m.WaitMS < 300 || m.Weight == nil || *m.Weight != 5 {
		t.Fatalf("%+v", m)
	}
	evs, _ := b.s.Events()
	var forced []store.Event
	for _, e := range evs {
		if e.Kind == store.EventCommandeForcee && e.RunID == runs[0].ID {
			forced = append(forced, e)
		}
	}
	if len(forced) != 1 || forced[0].RunID != runs[0].ID || forced[0].TicketID != 2 {
		t.Fatalf("%+v", evs)
	}
	if strings.Contains(forced[0].Message, "secret-de-commande") || !strings.Contains(forced[0].Message, "poids 5") {
		t.Fatal(forced[0].Message)
	}
}

// Une mesure abandonnée (Newton s'arrête pendant l'attente) n'écrit aucune ligne, pas même pour l'attente.
func TestAbandonedWaitWritesNoMeasure(t *testing.T) {
	t.Parallel()
	queued := make(chan struct{})
	var b *bench
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		switch ticketOfSpec(sp) {
		case 1:
			h.run("sleep 5 #w6")
			<-ctx.Done()
		case 2:
			afterRunning(t, b, 1)
			go func() {
				waitFor(t, "file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
				close(queued)
			}()
			h.hook("true #w5")
		}
	})
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	ctx, cancel := context.WithCancel(context.Background())
	b.e.Tick(ctx)
	<-queued
	b.e.CloseMeasureForTest()
	cancel()
	b.e.Wait()
	for _, tk := range []int64{1, 2} {
		if ms, _ := b.s.MeasuresByTicket(tk); len(ms) != 0 {
			t.Fatalf("ticket %d : %+v", tk, ms)
		}
	}
}

// Une commande qui tient double une commande bloquée devant elle.
func TestSmallCommandOvertakesBlockedOne(t *testing.T) {
	t.Parallel()
	var overtook atomic.Bool
	var b *bench
	var played sync.Map
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if _, again := played.LoadOrStore(ticketOfSpec(sp), true); again {
			return // le scénario ne se joue qu'à la première étape de chaque ticket
		}
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 1.5 #w6")
			a.Wait()
		case 2:
			afterRunning(t, b, 1)
			if c := h.run("true #w5"); c != nil {
				c.Wait()
			}
		case 3:
			waitFor(t, "grosse en file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
			if c := h.run("true #w1"); c != nil {
				s := b.e.SchedForTest()
				overtook.Store(len(s.Queue) == 1 && s.Queue[0].Weight == 5)
				c.Wait()
			}
		}
	})
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.ticket(t, "feature", "C")
	b.drain()
	if !overtook.Load() {
		t.Fatal("la petite commande n'a pas doublé la grosse")
	}
}

// Passé le seuil, la commande n'est plus doublée : la nouvelle petite attend et la grosse passe avant elle.
func TestProtectedCommandIsNotOvertaken(t *testing.T) {
	t.Parallel()
	var bigAt, smallAt atomic.Int64
	var held atomic.Bool
	var b *bench
	var played sync.Map
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if _, again := played.LoadOrStore(ticketOfSpec(sp), true); again {
			return // le scénario ne se joue qu'à la première étape de chaque ticket
		}
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 1.5 #w6")
			a.Wait()
		case 2:
			afterRunning(t, b, 1)
			if c := h.run("sleep 0.3 #w7"); c != nil {
				bigAt.Store(time.Now().UnixNano())
				c.Wait()
			}
		case 3:
			waitFor(t, "grosse en file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
			time.Sleep(400 * time.Millisecond) // le seuil est franchi
			go func() {
				waitFor(t, "petite en file", func() bool { return len(b.e.SchedForTest().Queue) == 2 })
				held.Store(b.e.SchedForTest().Used == 6)
			}()
			// Elle tient dans les 4 points libres, mais plus une fois la grosse (7) passée : elle part donc après elle.
			if c := h.run("true #w4"); c != nil {
				smallAt.Store(time.Now().UnixNano())
				c.Wait()
			}
		}
	})
	b.e.SetProtectAfterForTest(300 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.ticket(t, "feature", "C")
	b.drain()
	if !held.Load() || bigAt.Load() == 0 || smallAt.Load() <= bigAt.Load() {
		t.Fatalf("retenue : %v, grosse %d, petite %d", held.Load(), bigAt.Load(), smallAt.Load())
	}
}

// Une commande protégée passée de force ne retient plus celles qui la suivent : elles passent dès qu'elle finit.
func TestForcedPassReleasesHeldCommands(t *testing.T) {
	t.Parallel()
	var released atomic.Bool
	smallDone := make(chan struct{})
	var b *bench
	var played sync.Map
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if _, again := played.LoadOrStore(ticketOfSpec(sp), true); again {
			return // le scénario ne se joue qu'à la première étape de chaque ticket
		}
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 6 #w6")
			a.Wait()
		case 2:
			afterRunning(t, b, 1)
			if c := h.run("true #w5"); c != nil {
				c.Wait()
			}
			<-smallDone // la fin de cet agent ferait aussi réexaminer la file
		case 3:
			defer close(smallDone)
			waitFor(t, "grosse en file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
			time.Sleep(200 * time.Millisecond) // la grosse est protégée
			b.e.SetForceAfterForTest(time.Hour)
			start := time.Now()
			if c := h.run("true #w1"); c != nil {
				released.Store(time.Since(start) < 3*time.Second)
				c.Wait()
			}
		}
	})
	b.e.SetProtectAfterForTest(100 * time.Millisecond)
	b.e.SetForceAfterForTest(time.Second)
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.ticket(t, "feature", "C")
	b.drain()
	if !released.Load() {
		t.Fatal("la petite commande est restée retenue après le passage forcé")
	}
}

// Le franchissement du seuil n'est pas un événement : Sched() le montre et change la version une seule fois.
func TestSchedShowsProtectedCommand(t *testing.T) {
	t.Parallel()
	var ok atomic.Bool
	var b *bench
	var played sync.Map
	b = scripted(t, func(ctx context.Context, sp runner.Spec, h hooker) {
		if _, again := played.LoadOrStore(ticketOfSpec(sp), true); again {
			return
		}
		switch ticketOfSpec(sp) {
		case 1:
			a := h.run("sleep 1.5 #w6")
			waitFor(t, "file", func() bool { return len(b.e.SchedForTest().Queue) == 1 })
			before := b.e.SchedForTest()
			if before.Queue[0].Protected {
				t.Errorf("protégée trop tôt : %+v", before.Queue[0])
			}
			time.Sleep(600 * time.Millisecond)
			after, again := b.e.SchedForTest(), b.e.SchedForTest()
			if !after.Queue[0].Protected || after.Version != before.Version+1 || again.Version != after.Version {
				t.Errorf("protégée %v, versions %d %d %d", after.Queue[0].Protected, before.Version, after.Version, again.Version)
			}
			ok.Store(true)
			a.Wait()
		case 2:
			afterRunning(t, b, 1)
			if c := h.run("true #w5"); c != nil {
				c.Wait()
			}
		}
	})
	b.e.SetProtectAfterForTest(500 * time.Millisecond)
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	b.drain()
	if !ok.Load() {
		t.Fatal("scénario incomplet")
	}
}
