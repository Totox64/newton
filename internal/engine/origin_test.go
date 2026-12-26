package engine

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"newton/internal/quota"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// Le poids et son origine, avec le vrai calcul : fixés au passage au hook, enregistrés à la fin de la commande.
func TestCommandWeightOrigin(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	// 16 Go et 8 cœurs, part par défaut de 50 % : un pic de 1,2 Go est en tranche 2, de 6 Go en tranche 5.
	mi := filepath.Join(t.TempDir(), "meminfo")
	os.WriteFile(mi, []byte("MemTotal: 16777216 kB\n"), 0o600)
	q := quota.New(quota.Options{DataDir: data, Sysfs: t.TempDir(), MemInfo: mi, NCPU: 8, ProcCgroup: "0::/x\n",
		Exec: func(context.Context, string, ...string) ([]byte, error) { return nil, nil }})
	run := t.TempDir()
	e := New(Deps{Store: s, DataDir: data, RunDir: run, Quota: q, Self: "/bin/true"})
	if err := e.ensureMeasure(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.measure.close)
	m := e.measure

	p, _ := s.CreateProject("p", "u", "main")
	other, _ := s.CreateProject("autre", "v", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartProjectRun(p.ID, sub.ID, "eclaireur", "haiku")
	ro, _ := s.StartProjectRun(other.ID, sub.ID, "eclaireur", "haiku")
	add := func(runID int64, cmd string, peak int64) {
		cpu := int64(1)
		if err := s.AddCommandMeasure(store.CommandMeasure{RunID: runID, Command: cmd, StartedAt: time.Now(), DurationMS: 1000, PeakBytes: &peak, CPUMS: &cpu}); err != nil {
			t.Fatal(err)
		}
	}
	// Les mesures d'un autre projet ne servent pas.
	add(ro.ID, "go test ./x", 6<<30)
	m.register("marque", r.ID, "", runInfo{ProjectID: p.ID, ProjectName: p.Name, Workdir: WorktreeDir(data, p.Name, 0)})

	saved := 1 // mesures écrites dans le projet p
	finish := func(tok string) store.CommandMeasure {
		t.Helper()
		c := exec.Command("sleep", "0.05")
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		go c.Wait()
		m.Start(tok, c.Process.Pid)
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if ms, _ := s.MeasuresByRun(r.ID); len(ms) >= saved {
				saved++
				return ms[len(ms)-1]
			}
		}
		t.Fatal("mesure jamais écrite")
		return store.CommandMeasure{}
	}
	check := func(cmd string, weight int, origin string) {
		t.Helper()
		got := finish(m.Hook(context.Background(), "marque", cmd, false))
		if got.Command != cmd || got.Weight == nil || *got.Weight != weight || got.Origin != origin {
			t.Errorf("%q : poids %v origine %q, attendu %d %q", cmd, *got.Weight, got.Origin, weight, origin)
		}
	}

	check("go test ./a", 3, "départ")
	add(r.ID, "go test ./a", 1200<<20)
	saved++
	check("go test ./b", 2, "estimé")
	// Les passages ci-dessus, sans pic de RAM connu (pas de sous-groupe), ne pèsent pas dans l'apprentissage.
	check("go test ./a", 2, "appris")
	check("ls -l", 0, "aucune")

	// Une mesure arrivée pendant l'attente ne change ni le poids ni l'origine.
	m.mu.Lock()
	m.counted["bouchon"] = &cmdState{weight: 9}
	m.mu.Unlock()
	tok := make(chan string, 1)
	go func() { tok <- m.Hook(context.Background(), "marque", "go test ./c", false) }()
	for deadline := time.Now().Add(10 * time.Second); len(e.Sched().Queue) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("la commande n'attend pas")
		}
	}
	add(r.ID, "go test ./c", 6<<30)
	saved++
	m.release("bouchon")
	got := finish(<-tok)
	if got.Command != "go test ./c" || *got.Weight != 2 || got.Origin != "estimé" {
		t.Errorf("après attente : poids %d origine %q", *got.Weight, got.Origin)
	}
}

// Mesures illisibles : la commande passe au poids de départ, mais l'origine reste inconnue, car des mesures
// existent peut-être.
func TestCommandWeightOriginUnreadable(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	path := filepath.Join(data, "newton.db")
	s, err := storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, _ := s.CreateProject("p", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartProjectRun(p.ID, sub.ID, "eclaireur", "haiku")
	if err := s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: "go test ./a", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec("UPDATE command_measures SET duration_ms = 'illisible'"); err != nil {
		t.Fatal(err)
	}
	e := New(Deps{Store: s, DataDir: data, RunDir: t.TempDir(), Self: "/bin/true"})
	if err := e.ensureMeasure(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.measure.close)

	weight, origin := e.measure.defaultWeigh(runInfo{ProjectID: p.ID, ProjectName: p.Name}, "go test ./b")
	if weight != 3 || origin != "" {
		t.Errorf("poids %d origine %q, attendu 3 et une origine inconnue", weight, origin)
	}
}

// A command learned at 0 passes at once, holds no point and is still measured.
func TestCommandZeroWeight(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	mi := filepath.Join(t.TempDir(), "meminfo")
	os.WriteFile(mi, []byte("MemTotal: 16777216 kB\n"), 0o600)
	q := quota.New(quota.Options{DataDir: data, Sysfs: t.TempDir(), MemInfo: mi, NCPU: 8, ProcCgroup: "0::/x\n",
		Exec: func(context.Context, string, ...string) ([]byte, error) { return nil, nil }})
	e := New(Deps{Store: s, DataDir: data, RunDir: t.TempDir(), Quota: q, Self: "/bin/true"})
	if err := e.ensureMeasure(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.measure.close)
	m := e.measure
	e.SetProtectAfterForTest(0)

	p, _ := s.CreateProject("p", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartProjectRun(p.ID, sub.ID, "eclaireur", "haiku")
	m.register("marque", r.ID, "", runInfo{ProjectID: p.ID, ProjectName: p.Name, Workdir: WorktreeDir(data, p.Name, 0)})
	add := func(durationMS, peak int64) {
		t.Helper()
		cpu := int64(1)
		if err := s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: "go test ./a", StartedAt: time.Now(), DurationMS: durationMS, PeakBytes: &peak, CPUMS: &cpu}); err != nil {
			t.Fatal(err)
		}
	}
	saved := 0
	finish := func(tok string) store.CommandMeasure {
		t.Helper()
		c := exec.Command("sleep", "0.05")
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		go c.Wait()
		m.Start(tok, c.Process.Pid)
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if ms, _ := s.MeasuresByRun(r.ID); len(ms) > saved {
				saved = len(ms)
				return ms[len(ms)-1]
			}
		}
		t.Fatal("mesure jamais écrite")
		return store.CommandMeasure{}
	}
	check := func(got store.CommandMeasure, weight int, origin string) {
		t.Helper()
		if got.Weight == nil || *got.Weight != weight || got.Origin != origin {
			t.Errorf("%q : poids %v origine %q, attendu %d %q", got.Command, got.Weight, got.Origin, weight, origin)
		}
	}

	add(1000, 10<<20)
	saved++
	// The 10 points are taken and a protected command is waiting.
	m.mu.Lock()
	m.counted["bouchon"] = &cmdState{weight: 10}
	m.mu.Unlock()
	waiting := make(chan string, 1)
	// Another program: a command close to the light one would be estimated at 0 and would not wait.
	go func() { waiting <- m.Hook(context.Background(), "marque", "make b", false) }()
	for deadline := time.Now().Add(10 * time.Second); len(e.Sched().Queue) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("la commande n'attend pas")
		}
	}

	passed := make(chan string, 1)
	go func() { passed <- m.Hook(context.Background(), "marque", "go test ./a", false) }()
	var tok string
	select {
	case tok = <-passed:
	case <-time.After(10 * time.Second):
		t.Fatal("la commande de poids 0 attend")
	}
	if st := e.Sched(); tok == "" || st.Used != 10 || len(st.Queue) != 1 || !st.Queue[0].Protected {
		t.Errorf("jeton %q, points %d, file %+v", tok, st.Used, st.Queue)
	}
	check(finish(tok), 0, "appris")
	check(finish(m.Hook(context.Background(), "marque", "ls -l", false)), 0, "aucune")

	m.release("bouchon")
	<-waiting
	add(3000, 10<<20)
	saved++
	check(finish(m.Hook(context.Background(), "marque", "go test ./a", false)), 1, "appris")
}
