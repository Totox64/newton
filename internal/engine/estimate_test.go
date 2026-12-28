package engine

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/actweight"
	"newton/internal/quota"
	"newton/internal/store"
	"newton/internal/store/storetest"
)

// A command never seen but estimated at 0 passes at once even with the queue full, holds no point and is recorded
// with the weight 0 and the origin « estimé ».
func TestCommandEstimatedZeroWeight(t *testing.T) {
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

	p, _ := s.CreateProject("p", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	r, _ := s.StartProjectRun(p.ID, sub.ID, "eclaireur", "haiku")
	m.register("marque", r.ID, "", runInfo{ProjectID: p.ID, ProjectName: p.Name, Workdir: WorktreeDir(data, p.Name, 0)})
	peak, cpu := int64(10<<20), int64(1)
	if err := s.AddCommandMeasure(store.CommandMeasure{RunID: r.ID, Command: "go test ./a", StartedAt: time.Now(), DurationMS: 1000, PeakBytes: &peak, CPUMS: &cpu}); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.counted["bouchon"] = &cmdState{weight: actweight.Capacity}
	m.mu.Unlock()

	passed := make(chan string, 1)
	go func() { passed <- m.Hook(context.Background(), "marque", "go test ./b", false) }()
	var tok string
	select {
	case tok = <-passed:
	case <-time.After(10 * time.Second):
		t.Fatal("la commande estimée à 0 attend")
	}
	if st := e.Sched(); tok == "" || st.Used != actweight.Capacity || len(st.Queue) != 0 {
		t.Errorf("jeton %q, points %d, file %+v", tok, st.Used, st.Queue)
	}
	c := exec.Command("sleep", "0.05")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go c.Wait()
	m.Start(tok, c.Process.Pid)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		ms, _ := s.MeasuresByRun(r.ID)
		if len(ms) < 2 {
			continue
		}
		got := ms[len(ms)-1]
		if got.Command != "go test ./b" || got.Weight == nil || *got.Weight != 0 || got.Origin != "estimé" {
			t.Errorf("%q : poids %v origine %q, attendu 0 « estimé »", got.Command, got.Weight, got.Origin)
		}
		return
	}
	t.Fatal("mesure jamais écrite")
}

// threadCPU returns the CPU time of the current thread, as measured by the scheduler (schedstat). Call it from a
// locked thread.
func threadCPU(t *testing.T) time.Duration {
	t.Helper()
	b, err := os.ReadFile("/proc/thread-self/schedstat")
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(string(b), " ")
	n, err := strconv.ParseInt(first, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return time.Duration(n)
}

// With 10 000 varied measures already in the database, weighing a command takes under 2 s of CPU time, reading them
// included: the history serves the rule as soon as Newton starts. Waiting for a free core is not counted.
//
// .github/workflows/ci.yml runs this test by name: rename it there too, otherwise that step fails.
func TestWeighLongHistoryUnderTwoCPUSeconds(t *testing.T) {
	t.Parallel()
	if raceEnabled {
		t.Skip("lancé avec -race : le détecteur de courses ralentit trop SQLite pour mesurer un temps de réponse")
	}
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

	// Written in one transaction: one per measure would take minutes.
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := range 10_000 {
		cmd := fmt.Sprintf("cd pkg%d && go test ./pkg%d -run Test%d 2>&1 | tail -5 && python3 scripts/s%d.py --lot %d", i%40, i%97, i, i%211, i)
		if _, err := tx.Exec(`INSERT INTO command_measures (run_id, ticket_id, project_id, command, started_at, duration_ms, peak_bytes, cpu_ms)
			SELECT id, ticket_id, project_id, ?, ?, ?, ?, ? FROM runs WHERE id = ?`,
			cmd, start.Add(time.Duration(i)*time.Minute).Format(time.RFC3339Nano), 5000, int64(i%7)<<30, 100, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	q := QuotaState{}
	q.NCPU, q.MemTotal = 8, 16<<30
	const ceiling = 2 * time.Second
	// The weighing runs in this goroutine: alone on its thread, it leaves out what the other tests compute.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	began := threadCPU(t)
	book, err := ProjectBook(s, data, q, p)
	if err != nil {
		t.Fatal(err)
	}
	_, origin := book.Weigh("go test ./nouveau -run TestNouveau && python3 scripts/nouveau.py", WorktreeDir(data, p.Name, 0))
	used := threadCPU(t) - began
	t.Logf("pesée avec 10 000 mesures : %s de temps CPU", used)
	if origin != actweight.OriginEstimated {
		t.Errorf("origine %q, attendu « estimé » : les mesures n'ont pas servi", origin)
	}
	if used >= ceiling {
		t.Errorf("pesée en %s de temps CPU, attendu moins de %s", used, ceiling)
	}
}
