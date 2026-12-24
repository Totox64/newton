package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/quota"
	"newton/internal/runner"
)

// sysCmds est un faux systemd : il note les commandes et répond comme un systemd utilisateur qui délègue cpu et memory.
type sysCmds struct {
	mu    sync.Mutex
	calls []string
	fail  func(call string) error
}

const userRoot = "user.slice/user-1.slice/user@1.service"

func (s *sysCmds) exec(_ context.Context, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	s.mu.Lock()
	s.calls = append(s.calls, call)
	s.mu.Unlock()
	if s.fail != nil {
		if err := s.fail(call); err != nil {
			return nil, err
		}
	}
	if strings.HasSuffix(call, "show -p ControlGroup --value") {
		return []byte("/" + userRoot + "\n"), nil
	}
	return nil, nil
}

func (s *sysCmds) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func (s *sysCmds) count(prefix string) int {
	n := 0
	for _, c := range s.got() {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// quotaBench ajoute au banc un gestionnaire de plafond sur un faux systemd et un faux /sys/fs/cgroup.
type quotaBench struct {
	*bench
	sys *sysCmds
	sfs string
}

func newQuotaBench(t *testing.T) *quotaBench {
	t.Helper()
	b := newBench(t)
	sfs := t.TempDir()
	dir := filepath.Join(sfs, userRoot)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o644)
	mi := filepath.Join(t.TempDir(), "meminfo")
	os.WriteFile(mi, []byte("MemTotal: 16777216 kB\n"), 0o644)
	sys := &sysCmds{}
	b.quota = quota.New(quota.Options{DataDir: b.data, Exec: sys.exec, Sysfs: sfs, MemInfo: mi, NCPU: 8, ProcCgroup: "0::/x\n"})
	b.e = engine.New(b.deps())
	return &quotaBench{bench: b, sys: sys, sfs: sfs}
}

// sliceOf rend la slice d'exécution où un lancement a été placé (argument --slice= du préfixe).
func sliceOf(sp runner.Spec) string {
	for _, a := range sp.Wrap {
		if v, ok := strings.CutPrefix(a, "--slice="); ok {
			return v
		}
	}
	return ""
}

// setOOM écrit le compteur memory.events de la slice d'une exécution, comme le fait le noyau.
func (q *quotaBench) setOOM(slice string, n int) {
	dir := filepath.Join(q.sfs, userRoot, quota.SlicePath(slice))
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "memory.events"), []byte(fmt.Sprintf("low 0\noom_kill %d\n", n)), 0o644)
}

// Une slice est créée, utilisée par le lancement, puis arrêtée, pour chaque exécution.
func TestQuotaSlicePerRun(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.happy()
	q.ticket(t, "feature", "Filtre")
	q.drain()
	calls := q.f.all()
	if len(calls) == 0 {
		t.Fatal("aucune exécution")
	}
	for _, c := range calls {
		s := sliceOf(c)
		if s == "" || c.Wrap[0] != "systemd-run" {
			t.Fatalf("pas de préfixe : %v", c.Wrap)
		}
		if q.sys.count("systemctl --user start "+s) != 1 || q.sys.count("systemctl --user stop "+s) != 1 {
			t.Fatalf("slice %s : %v", s, q.sys.got())
		}
	}
	runs, _ := q.s.RunsByTicket(1)
	for _, r := range runs {
		if r.OOMKills != 0 || r.Status != "done" {
			t.Fatalf("%+v", r)
		}
	}
}

// Sans Quota, aucun préfixe : les exécutions sont celles d'avant.
func TestNoQuotaNoWrap(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.ticket(t, "feature", "Filtre")
	b.drain()
	for _, c := range b.f.all() {
		if len(c.Wrap) != 0 {
			t.Fatal(c.Wrap)
		}
	}
	if st := b.e.QuotaStatus(); st.Applied || st.Reason == "" {
		t.Fatalf("%+v", st)
	}
}

// Une erreur de systemd ne bloque pas l'exécution : elle part sans plafond, l'erreur est gardée avec l'exécution.
func TestQuotaSystemdErrorDoesNotBlock(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.sys.fail = func(c string) error {
		if strings.Contains(c, "start newton-") && strings.Contains(c, "-r1.slice") {
			return errors.New("Failed to start slice: boom")
		}
		return nil
	}
	q.happy()
	q.ticket(t, "feature", "Filtre")
	q.drain()
	first := q.f.all()[0]
	if len(first.Wrap) != 0 {
		t.Fatalf("la première exécution aurait dû partir sans plafond : %v", first.Wrap)
	}
	st := q.e.QuotaStatus()
	if st.LastErrRun != 1 || !strings.Contains(st.LastErr, "boom") {
		t.Fatalf("%+v", st)
	}
	runs, _ := q.s.RunsByTicket(1)
	if runs[0].Status != "done" {
		t.Fatalf("%+v", runs[0])
	}
}

// Les arrêts du plafond mémoire sont comptés sur l'exécution et relus après la réouverture de la base.
func TestQuotaOOMKillsRecorded(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.happy()
	q.f.do("analyste", func(string) {
		for _, c := range q.f.callsOf("analyste") {
			q.setOOM(sliceOf(c), 2)
		}
	})
	q.ticket(t, "feature", "Filtre")
	q.drain()
	runs, _ := q.s.RunsByTicket(1)
	if runs[0].Agent != "analyste" || runs[0].OOMKills != 2 || runs[0].Status != "done" {
		t.Fatalf("%+v", runs[0])
	}
	for _, r := range runs[1:] {
		if r.OOMKills != 0 {
			t.Fatalf("%+v", r)
		}
	}
}

// Critère 17 : le CLI tué par le plafond mémoire fait échouer l'exécution avec un message qui le dit ; la règle
// d'échec existante s'applique (une relance, puis arrêt).
func TestQuotaKilledCLIMessage(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.happy()
	d := q.deps()
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		res, _ := q.f.run(ctx, sp)
		q.setOOM(sliceOf(sp), 2)
		return res, fmt.Errorf("%w : %w", runner.ErrKilled, runner.ErrNoResult)
	}
	q.e = engine.New(d)
	q.ticket(t, "feature", "Filtre")
	q.drain()
	runs, _ := q.s.RunsByTicket(1)
	if len(runs) != 2 {
		t.Fatalf("une relance puis l'arrêt : %d exécutions", len(runs))
	}
	for _, r := range runs {
		if r.Status != "failed" || r.OOMKills != 2 || !strings.Contains(r.Error, "CLI tué : plafond mémoire atteint (RAM 50 % = 8 Go)") {
			t.Fatalf("%+v", r)
		}
	}
	if tk, _ := q.s.Ticket(1); tk.State != "failed" && tk.State != "stopped" && tk.State != "blocked" {
		t.Logf("état du ticket : %s", tk.State)
	}
}

// Tué par SIGKILL sans arrêt du plafond mémoire (compteur à 0) : l'erreur ne parle pas du plafond.
func TestQuotaKilledWithoutOOMKeepsError(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.happy()
	d := q.deps()
	d.Run = func(ctx context.Context, sp runner.Spec) (runner.Result, error) {
		return runner.Result{}, fmt.Errorf("%w : autre cause", runner.ErrKilled)
	}
	q.e = engine.New(d)
	q.ticket(t, "feature", "Filtre")
	q.drain()
	runs, _ := q.s.RunsByTicket(1)
	if strings.Contains(runs[0].Error, "plafond") || runs[0].OOMKills != 0 {
		t.Fatalf("%+v", runs[0])
	}
}

// Au démarrage : tout ce qu'une instance précédente a laissé est arrêté, puis la part enregistrée est appliquée.
func TestQuotaRecoverResetsThenApplies(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	q.s.SetMachineShare(30, 60)
	if err := q.e.Recover(); err != nil {
		t.Fatal(err)
	}
	c := q.sys.got()
	var stop, start, set = -1, -1, -1
	for i, x := range c {
		switch {
		case strings.HasPrefix(x, "systemctl --user stop ") && stop < 0:
			stop = i
		case strings.HasPrefix(x, "systemctl --user set-property --runtime ") && strings.Contains(x, "CPUQuota=240%"):
			set = i
		case strings.HasPrefix(x, "systemctl --user start ") && start < 0:
			start = i
		}
	}
	if stop < 0 || set < 0 || !(stop < start && start < set) {
		t.Fatalf("stop=%d start=%d set=%d : %v", stop, start, set, c)
	}
}

// SetShare enregistre puis applique tout de suite ; la part survit en base.
func TestQuotaSetShareAppliesNow(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	if err := q.e.SetShare(20, 70); err != nil {
		t.Fatal(err)
	}
	cpu, mem, _ := q.s.MachineShare()
	if cpu != 20 || mem != 70 {
		t.Fatal(cpu, mem)
	}
	if q.sys.count("systemctl --user set-property --runtime") != 1 || !strings.Contains(strings.Join(q.sys.got(), "\n"), "CPUQuota=160%") {
		t.Fatalf("%v", q.sys.got())
	}
	if st := q.e.QuotaStatus(); st.CPU != 20 || st.Mem != 70 {
		t.Fatalf("%+v", st)
	}
}

// À l'arrêt du moteur, la slice de l'instance est arrêtée.
func TestQuotaStoppedWithEngine(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.e.Run(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if q.sys.count("systemctl --user stop newton-") < 1 {
		t.Fatalf("%v", q.sys.got())
	}
}

// cgDaemon est un faux démon Docker : il rend son pilote de cgroup et note les corps de création.
type cgDaemon struct {
	mu     sync.Mutex
	driver string
	bodies []map[string]any
}

func (d *cgDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case r.URL.Path == "/_ping":
		io.WriteString(w, "OK")
	case r.URL.Path == "/info":
		json.NewEncoder(w).Encode(map[string]string{"CgroupDriver": d.driver, "CgroupVersion": "2"})
	case r.Method == "POST" && r.URL.Path == "/containers/create":
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		d.bodies = append(d.bodies, b)
		w.WriteHeader(201)
		io.WriteString(w, `{"Id":"c1"}`)
	case r.URL.Path == "/containers/json" || r.URL.Path == "/networks":
		io.WriteString(w, "[]")
	case r.URL.Path == "/volumes":
		io.WriteString(w, `{"Volumes":[]}`)
	default:
		w.WriteHeader(204)
	}
}

func startCgDaemon(t *testing.T, driver string) (*cgDaemon, string) {
	t.Helper()
	sock := filepath.Join(shortTemp(t), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := &cgDaemon{driver: driver}
	srv := &http.Server{Handler: d}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return d, sock
}

// createViaProxy fait créer un conteneur à travers le proxy de l'exécution, comme le ferait un agent.
func createViaProxy(t *testing.T, sp runner.Spec) {
	t.Helper()
	for _, kv := range sp.Env {
		if sock, ok := strings.CutPrefix(kv, "DOCKER_HOST=unix://"); ok {
			c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			}}}
			r, err := c.Post("http://docker/containers/create", "application/json", strings.NewReader(`{"Image":"x"}`))
			if err != nil {
				t.Error(err)
				return
			}
			r.Body.Close()
		}
	}
}

// Critère 12 (partie faux démon) : avec le pilote systemd, le conteneur est rangé dans la slice de l'exécution ;
// le statut dit que les conteneurs sont plafonnés.
func TestQuotaDockerCappedWithSystemdDriver(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	d, sock := startCgDaemon(t, "systemd")
	deps := q.deps()
	deps.DockerSock = sock
	q.e = engine.New(deps)
	q.happy()
	q.f.do("analyste", func(string) { createViaProxy(t, q.f.callsOf("analyste")[0]) })
	q.ticket(t, "feature", "Filtre")
	q.drain()
	slice := sliceOf(q.f.callsOf("analyste")[0])
	d.mu.Lock()
	bodies := d.bodies
	d.mu.Unlock()
	if len(bodies) != 1 {
		t.Fatalf("%v", bodies)
	}
	hc, _ := bodies[0]["HostConfig"].(map[string]any)
	if slice == "" || hc["CgroupParent"] != slice {
		t.Fatalf("slice %q, corps %v", slice, bodies[0])
	}
	if st := q.e.QuotaStatus(); !st.DockerPresent || !st.DockerCapped || st.DockerWhy != "" {
		t.Fatalf("%+v", st)
	}
}

// Avec le pilote cgroupfs, rien n'est imposé aux conteneurs et le statut dit « conteneurs non plafonnés ».
func TestQuotaDockerUncappedWithCgroupfs(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	d, sock := startCgDaemon(t, "cgroupfs")
	deps := q.deps()
	deps.DockerSock = sock
	q.e = engine.New(deps)
	q.happy()
	q.f.do("analyste", func(string) { createViaProxy(t, q.f.callsOf("analyste")[0]) })
	q.ticket(t, "feature", "Filtre")
	q.drain()
	d.mu.Lock()
	bodies := d.bodies
	d.mu.Unlock()
	if len(bodies) != 1 {
		t.Fatalf("%v", bodies)
	}
	if _, ok := bodies[0]["HostConfig"]; ok {
		t.Fatalf("rien ne devait être imposé : %v", bodies[0])
	}
	st := q.e.QuotaStatus()
	if !st.DockerPresent || st.DockerCapped || !strings.Contains(st.DockerWhy, "cgroupfs") {
		t.Fatalf("%+v", st)
	}
}

// Sans Docker réservé, rien à plafonner : pas d'avertissement.
func TestQuotaNoDockerNoWarning(t *testing.T) {
	t.Parallel()
	q := newQuotaBench(t)
	if st := q.e.QuotaStatus(); st.DockerPresent || st.DockerCapped {
		t.Fatalf("%+v", st)
	}
}
