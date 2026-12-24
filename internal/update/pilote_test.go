package update_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/update"
)

type fakeEngine struct {
	mu       sync.Mutex
	activity engine.Activity
	frozen   bool
	held     bool
	holds    []bool // every call to Hold, in order
}

func (f *fakeEngine) set(a engine.Activity) { f.mu.Lock(); f.activity = a; f.mu.Unlock() }
func (f *fakeEngine) Activity() engine.Activity {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.activity
}
func (f *fakeEngine) Freeze() (engine.Activity, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frozen = f.activity.Calm()
	return f.activity, f.frozen
}
func (f *fakeEngine) Hold(on bool) {
	f.mu.Lock()
	f.held = on
	f.holds = append(f.holds, on)
	f.mu.Unlock()
}
func (f *fakeEngine) isHeld() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.held }
func (f *fakeEngine) Thaw()        { f.mu.Lock(); f.frozen = false; f.mu.Unlock() }

type pilotBench struct {
	t        *testing.T
	p        *update.Pilot
	e        *fakeEngine
	s        *store.Store
	d        update.Dir
	newer    string
	buildErr error
	builds   []string
	restarts int
	during   func() // joué pendant la construction
}

func newPilot(t *testing.T) *pilotBench {
	t.Helper()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, _ := s.CreateProject("newton", "u", "main")
	s.SetNewton(p.ID, true)
	b := &pilotBench{t: t, e: &fakeEngine{}, s: s, d: update.DirOf(data), newer: "bbb"}
	b.p = b.pilot("")
	return b
}

// pilot rend un pilote neuf sur la même base : c'est un redémarrage de Newton.
func (b *pilotBench) pilot(unavailable string) *update.Pilot {
	return &update.Pilot{Store: b.s, Engine: b.e, Dir: b.d, Commit: "aaa", Unavailable: unavailable,
		Check: func(context.Context) (string, error) { return b.newer, nil },
		Build: func(_ context.Context, commit string) error {
			b.builds = append(b.builds, commit)
			if b.during != nil {
				b.during()
			}
			return b.buildErr
		},
		Restart: func() { b.restarts++ },
	}
}

// pass fait une vérification de main puis un passage du pilote.
func (b *pilotBench) pass() update.Status {
	b.t.Helper()
	b.p.CheckNow(context.Background())
	return b.step()
}

func (b *pilotBench) step() update.Status {
	b.t.Helper()
	b.p.Step(context.Background())
	st, err := b.p.Status()
	if err != nil {
		b.t.Fatal(err)
	}
	return st
}

func (b *pilotBench) auto() {
	b.t.Helper()
	if err := b.p.SetAuto(true); err != nil {
		b.t.Fatal(err)
	}
}

func (b *pilotBench) pending() *update.Pending {
	s, err := b.d.State()
	if err != nil {
		b.t.Fatal(err)
	}
	return s.Pending
}

func TestPilotOffOnlySignals(t *testing.T) {
	b := newPilot(t)
	st := b.pass()
	if st.Auto || st.Newer != "bbb" || b.p.Newer() != "bbb" || st.Phase != "" || len(b.builds) != 0 {
		t.Fatalf("%+v %v", st, b.builds)
	}
}

func TestPilotWaitsForCalmThenSwitches(t *testing.T) {
	b := newPilot(t)
	b.auto()
	b.e.set(engine.Activity{Agents: 2, Queued: 1})
	st := b.pass()
	if st.Phase != update.PhaseWaiting || st.Waiting != "2 agents en cours, 1 commande en attente." || len(b.builds) != 0 || b.e.frozen {
		t.Fatalf("%+v", st)
	}
	b.e.set(engine.Activity{})
	st = b.step()
	p := b.pending()
	if st.Phase != update.PhaseStopping || st.Target != "bbb" || b.restarts != 1 || !b.e.frozen ||
		p == nil || p.Commit != "bbb" || p.From != "aaa" || p.Attempt == "" || p.Backup != "" {
		t.Fatalf("%+v %+v %d", st, p, b.restarts)
	}
	b.step()
	if b.restarts != 1 || len(b.builds) != 1 {
		t.Fatal("la bascule n'est demandée qu'une fois", b.restarts, b.builds)
	}
}

// Un agent parti pendant la construction : Newton attend, sans reconstruire.
func TestPilotChecksCalmAgainBeforeStopping(t *testing.T) {
	b := newPilot(t)
	b.auto()
	b.during = func() { b.e.set(engine.Activity{Integrations: 1}) }
	if st := b.pass(); st.Phase != update.PhaseWaiting || st.Waiting != "1 intégration en cours." || b.restarts != 0 || b.pending() != nil {
		t.Fatalf("%+v", st)
	}
	b.e.set(engine.Activity{})
	if st := b.step(); st.Phase != update.PhaseStopping || len(b.builds) != 1 {
		t.Fatalf("%+v %v", st, b.builds)
	}
}

func TestPilotSwitchedOffDuringBuild(t *testing.T) {
	b := newPilot(t)
	b.auto()
	b.during = func() { b.p.SetAuto(false) }
	if st := b.pass(); st.Phase != "" || b.restarts != 0 || b.e.frozen {
		t.Fatalf("%+v", st)
	}
}

func TestPilotButton(t *testing.T) {
	for _, auto := range []bool{false, true} {
		b := newPilot(t)
		if err := b.p.SetAuto(auto); err != nil {
			t.Fatal(err)
		}
		if err := b.p.Request(); err == nil {
			t.Fatal("rien à mettre à jour : la demande doit être refusée")
		}
		b.p.CheckNow(context.Background())
		b.e.set(engine.Activity{Agents: 1})
		if err := b.p.Request(); err != nil {
			t.Fatal(err)
		}
		if st := b.step(); !st.Busy() || st.Phase != update.PhaseWaiting || st.Waiting != "1 agent en cours." {
			t.Fatalf("%+v", st)
		}
		if err := b.p.Request(); err == nil {
			t.Fatal("déjà demandée")
		}
		b.e.set(engine.Activity{})
		if st := b.step(); st.Phase != update.PhaseStopping {
			t.Fatalf("%v %+v", auto, st)
		}
	}
}

func TestPilotFailedVersionIsNotRetriedAlone(t *testing.T) {
	b := newPilot(t)
	b.auto()
	b.buildErr = update.BuildError{Output: "undefined: x"}
	st := b.pass()
	if !st.NewerFailed || st.Phase != "" || st.Busy() || st.Last == nil || st.Last.Stage != store.StageConstruction ||
		st.Last.RolledBack || st.Last.TicketID == 0 || b.e.frozen || b.restarts != 0 {
		t.Fatalf("%+v %+v", st, st.Last)
	}
	b.pass()
	b.p = b.pilot("") // redémarrage
	b.pass()
	if len(b.builds) != 1 {
		t.Fatal("version retentée seule", b.builds)
	}
	if err := b.p.Request(); err != nil {
		t.Fatal(err)
	}
	b.step()
	tickets, _ := b.s.TicketsByProject(1)
	if len(b.builds) != 2 || len(tickets) != 1 {
		t.Fatal(b.builds, len(tickets))
	}
	b.newer, b.buildErr = "ccc", nil
	if st := b.pass(); st.Phase != update.PhaseStopping || b.pending().Commit != "ccc" {
		t.Fatalf("%+v", st)
	}
}

func TestPilotPostponed(t *testing.T) {
	b := newPilot(t)
	b.auto()
	b.buildErr = update.Postponed{Reason: "Dépôt distant injoignable.", Err: errors.New("x")}
	st := b.pass()
	if st.Postponed != "Dépôt distant injoignable." || st.Busy() || st.NewerFailed || st.Last != nil || st.Phase != "" {
		t.Fatalf("%+v", st)
	}
	b.step()
	if len(b.builds) != 1 {
		t.Fatal("réessai avant la vérification suivante", b.builds)
	}
	b.buildErr = nil
	if st := b.pass(); st.Postponed != "" || st.Phase != update.PhaseStopping {
		t.Fatalf("%+v", st)
	}
}

func TestPilotUnavailable(t *testing.T) {
	b := newPilot(t)
	b.p = b.pilot("Instance de test.")
	b.s.SetAutoUpdate(true)
	st := b.pass()
	if st.Unavailable != "Instance de test." || len(b.builds) != 0 || st.Newer != "bbb" {
		t.Fatalf("%+v %v", st, b.builds)
	}
	if b.p.Request() == nil || b.p.SetAuto(false) == nil {
		t.Fatal("bouton et interrupteur doivent être refusés")
	}
}

// Le résultat laissé par le lanceur est enregistré une fois, puis retiré de l'état.
func TestPilotRecordsTheLauncherResult(t *testing.T) {
	b := newPilot(t)
	res := &store.Update{Attempt: "a1", Commit: "bbb", From: "aaa", Stage: store.StageControle, Error: "boum", RolledBack: true, At: time.Now()}
	if err := b.d.SaveState(update.State{Result: res, Previous: "000"}); err != nil {
		t.Fatal(err)
	}
	rev := b.p.Revision()
	b.p.Record()
	b.p.Record()
	st, _ := b.d.State()
	last, ok, _ := b.s.LastUpdate()
	if st.Result != nil || st.Previous != "000" || !ok || last.Attempt != "a1" || b.p.Revision() == rev {
		t.Fatal(st, last)
	}
}

// Run vérifie main tout de suite quand on le prévient d'une fusion.
func TestPilotNotify(t *testing.T) {
	b := newPilot(t)
	var mu sync.Mutex
	checks := 0
	b.p.Check = func(context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		checks++
		return "", nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { b.p.Run(ctx); close(done) }()
	count := func() int { mu.Lock(); defer mu.Unlock(); return checks }
	wait := func(n int) {
		for deadline := time.Now().Add(5 * time.Second); count() < n; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("pas de vérification", n)
			}
		}
	}
	wait(1)
	b.p.Notify()
	wait(2)
	cancel()
	<-done
}
