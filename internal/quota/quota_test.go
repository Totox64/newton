package quota

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func TestLimits(t *testing.T) {
	got := Limits(50, 50, 8, 16<<30)
	want := []string{"CPUQuota=400%", "MemoryMax=8589934592", "MemorySwapMax=0"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("%v", got)
	}
	if g := Limits(10, 90, 4, 1000); g[0] != "CPUQuota=40%" || g[1] != "MemoryMax=900" {
		t.Fatalf("%v", g)
	}
}

func TestValidShare(t *testing.T) {
	for _, s := range []string{"10", "11", "50", "89", "90"} {
		if v, err := ValidShare(s); err != nil || strconv.Itoa(v) != strings.TrimSpace(s) {
			t.Fatalf("%q : %d %v", s, v, err)
		}
	}
	if v, err := ValidShare(" 30 "); err != nil || v != 30 {
		t.Fatal(v, err)
	}
	for _, s := range []string{"9", "91", "50.5", "", " ", "abc", "-20", "0", "1e1", "5 0"} {
		if _, err := ValidShare(s); err == nil {
			t.Fatalf("%q accepté", s)
		}
	}
}

func TestSliceName(t *testing.T) {
	h := dirHash("/data/newton")
	if len(h) != 8 {
		t.Fatal(h)
	}
	for _, c := range []string{
		"0::/user.slice/user-1000.slice/user@1000.service/app.slice/newton.service\n",
		"0::/user.slice/user-1000.slice/session-3.scope\n",
		"",
		"0::/user.slice/user-1000.slice/user@1000.service/newton.slice/newton-zzzz.slice/x.scope\n", // pas un nom d'instance
	} {
		if got := SliceName(c, "/data/newton"); got != "newton-"+h+".slice" {
			t.Fatalf("%q -> %s", c, got)
		}
	}
	nested := "0::/user.slice/user-1000.slice/user@1000.service/newton.slice/newton-abcd1234.slice/newton-abcd1234-r7.slice/run-x.scope\n"
	if got := SliceName(nested, "/data/newton"); got != "newton-abcd1234-r7-"+h+".slice" {
		t.Fatal(got)
	}
	if dirHash("/a") == dirHash("/b") {
		t.Fatal("collision")
	}
}

func TestSlicePath(t *testing.T) {
	if got := SlicePath("newton-abcd1234-r7-ef012345.slice"); got !=
		"newton.slice/newton-abcd1234.slice/newton-abcd1234-r7.slice/newton-abcd1234-r7-ef012345.slice" {
		t.Fatal(got)
	}
	if got := SlicePath("newton-abcd1234.slice"); got != "newton.slice/newton-abcd1234.slice" {
		t.Fatal(got)
	}
}

func TestParseMemInfo(t *testing.T) {
	n, err := parseMemInfo("MemTotal:       16253952 kB\nMemFree:         100 kB\n")
	if err != nil || n != 16253952*1024 {
		t.Fatal(n, err)
	}
	if _, err := parseMemInfo("MemFree: 1 kB\n"); err == nil {
		t.Fatal("attendu une erreur")
	}
}

func TestParseOOMKills(t *testing.T) {
	if n := parseOOMKills("low 0\nhigh 0\nmax 12\noom 3\noom_kill 2\noom_group_kill 0\n"); n != 2 {
		t.Fatal(n)
	}
	if n := parseOOMKills("low 0\n"); n != 0 {
		t.Fatal(n)
	}
}

func TestGB(t *testing.T) {
	if got := GB(8375186227); got != "7,8 Go" {
		t.Fatal(got)
	}
	if got := GB(16 << 30); got != "16 Go" {
		t.Fatal(got)
	}
}

// fake enregistre les commandes lancées et rend ce que le test a prévu.
type fake struct {
	mu    sync.Mutex
	calls []string
	fail  func(call string) error
	out   map[string]string
}

func (f *fake) exec(ctx context.Context, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
	if f.fail != nil {
		if err := f.fail(call); err != nil {
			return nil, err
		}
	}
	return []byte(f.out[call]), nil
}

func (f *fake) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

const showCG = "systemctl --user show -p ControlGroup --value"

// sysfs construit un faux /sys/fs/cgroup dont le gestionnaire utilisateur délègue les contrôleurs donnés.
func sysfs(t *testing.T, controllers string) string {
	root := t.TempDir()
	dir := filepath.Join(root, "user.slice/user-1.slice/user@1.service")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "cgroup.controllers"), []byte(controllers+"\n"), 0o644)
	return root
}

func opts(t *testing.T, f *fake, controllers string) Options {
	mi := filepath.Join(t.TempDir(), "meminfo")
	os.WriteFile(mi, []byte("MemTotal: 16777216 kB\n"), 0o644)
	return Options{DataDir: "/data/x", Exec: f.exec, Sysfs: sysfs(t, controllers), MemInfo: mi, NCPU: 8, ProcCgroup: "0::/user.slice/x.scope\n"}
}

func newFake() *fake {
	return &fake{out: map[string]string{showCG: "/user.slice/user-1.slice/user@1.service\n"}}
}

// Sans systemd utilisateur, le gestionnaire est sans plafond et le dit : aucune commande ne part.
func TestDetectNoSystemd(t *testing.T) {
	f := newFake()
	f.fail = func(string) error { return errors.New("exec: systemctl: not found") }
	m := New(opts(t, f, "cpu memory"))
	st := m.Status()
	if st.Applied || !strings.Contains(st.Reason, "systemd utilisateur absent") {
		t.Fatalf("%+v", st)
	}
	if err := m.Apply(50, 50); err != nil {
		t.Fatal(err)
	}
	slice, err := m.StartRun(3)
	if slice != "" || err != nil || m.Wrap(slice) != nil || m.FinishRun(slice) != 0 {
		t.Fatal(slice, err)
	}
	m.Reset()
	m.Stop()
	if c := f.got(); len(c) != 1 || c[0] != showCG {
		t.Fatalf("%v", c)
	}
}

func TestDetectMissingController(t *testing.T) {
	for _, c := range []struct{ have, missing string }{{"cpu pids", "memory"}, {"memory pids", "cpu"}} {
		m := New(opts(t, newFake(), c.have))
		st := m.Status()
		if st.Applied || st.Reason != "contrôleur "+c.missing+" non délégué" {
			t.Fatalf("%+v", st)
		}
		if s, _ := m.StartRun(1); s != "" || m.Wrap("") != nil {
			t.Fatal("pas de plafond attendu")
		}
	}
}

func TestDetectOK(t *testing.T) {
	m := New(opts(t, newFake(), "cpu memory pids"))
	st := m.Status()
	if !st.Applied || st.Reason != "" || st.NCPU != 8 || st.MemTotal != 16<<30 {
		t.Fatalf("%+v", st)
	}
}

func TestApplyAndStartRun(t *testing.T) {
	f := newFake()
	m := New(opts(t, f, "cpu memory"))
	h := dirHash("/data/x")
	inst := "newton-" + h + ".slice"
	if err := m.Apply(25, 40); err != nil {
		t.Fatal(err)
	}
	slice, err := m.StartRun(7)
	if err != nil || slice != "newton-"+h+"-r7.slice" {
		t.Fatal(slice, err)
	}
	wrap := m.Wrap(slice)
	wantWrap := "systemd-run --user --scope --quiet --collect -p OOMPolicy=continue --slice=" + slice + " --"
	if strings.Join(wrap, " ") != wantWrap {
		t.Fatalf("%v", wrap)
	}
	want := []string{
		showCG,
		"systemctl --user start " + inst,
		"systemctl --user set-property --runtime " + inst + " CPUQuota=200% MemoryMax=6871947673 MemorySwapMax=0",
		"systemctl --user start " + slice,
	}
	if strings.Join(f.got(), "\n") != strings.Join(want, "\n") {
		t.Fatalf("%v", f.got())
	}
	// Toute unité visée porte le préfixe de l'instance : jamais newton-docker (critère 15).
	for _, c := range f.got()[1:] {
		if !strings.Contains(c, "newton-"+h) || strings.Contains(c, "newton-docker") {
			t.Fatal(c)
		}
	}
	if st := m.Status(); st.CPU != 25 || st.Mem != 40 {
		t.Fatalf("%+v", st)
	}
}

func TestFinishRunReadsOOMThenStops(t *testing.T) {
	f := newFake()
	o := opts(t, f, "cpu memory")
	m := New(o)
	h := dirHash("/data/x")
	slice := "newton-" + h + "-r7.slice"
	dir := filepath.Join(o.Sysfs, "user.slice/user-1.slice/user@1.service", SlicePath(slice))
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "memory.events"), []byte("low 0\noom 2\noom_kill 2\n"), 0o644)
	if n := m.FinishRun(slice); n != 2 {
		t.Fatal(n)
	}
	calls := f.got()
	if last := calls[len(calls)-1]; last != "systemctl --user stop "+slice {
		t.Fatalf("%v", calls)
	}
	// Sans memory.events lisible, le compteur vaut 0 et la slice est arrêtée quand même.
	if n := m.FinishRun("newton-" + h + "-r8.slice"); n != 0 {
		t.Fatal(n)
	}
}

func TestResetAndStopStopInstanceSlice(t *testing.T) {
	f := newFake()
	m := New(opts(t, f, "cpu memory"))
	inst := "newton-" + dirHash("/data/x") + ".slice"
	m.Reset()
	m.Stop()
	c := f.got()
	if len(c) != 5 || c[1] != "systemctl --user stop "+inst || c[2] != "systemctl --user revert "+inst || c[3] != c[1] {
		t.Fatalf("%v", c)
	}
}

// Une erreur de systemd est gardée avec l'exécution concernée : le plafond n'est jamais ignoré en silence.
func TestSystemdErrorKept(t *testing.T) {
	f := newFake()
	f.fail = func(c string) error {
		if strings.HasPrefix(c, "systemctl --user start newton-") && strings.Contains(c, "-r9.slice") {
			return errors.New("Failed to start: boom")
		}
		return nil
	}
	m := New(opts(t, f, "cpu memory"))
	slice, err := m.StartRun(9)
	if err == nil || slice != "" {
		t.Fatal(slice, err)
	}
	st := m.Status()
	if st.LastErr == "" || st.LastErrRun != 9 || !strings.Contains(st.LastErr, "boom") {
		t.Fatalf("%+v", st)
	}
	// Une exécution suivante réussie ne l'efface pas : l'utilisateur doit pouvoir le lire.
	if s, err := m.StartRun(10); err != nil || s == "" {
		t.Fatal(s, err)
	}
	if m.Status().LastErrRun != 9 {
		t.Fatal("erreur perdue")
	}
}

// lockedOpts donne des options sur faux systemd avec un dossier de verrous et un faux cgroup.
func lockedOpts(t *testing.T, f *fake) Options {
	o := opts(t, f, "cpu memory")
	o.LockDir = t.TempDir()
	return o
}

// holdLock ouvre le fichier de verrou d'un groupe et le verrouille, comme le ferait une instance vivante.
func holdLock(t *testing.T, dir, name string) *os.File {
	t.Helper()
	fl, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(fl.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fl.Close() })
	return fl
}

func freeLock(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func setEvents(t *testing.T, o Options, name, events string) {
	t.Helper()
	dir := filepath.Join(o.Sysfs, "user.slice/user-1.slice/user@1.service", SlicePath(name))
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "cgroup.events"), []byte(events), 0o644)
}

func TestApplyHoldsGroupLockUntilStop(t *testing.T) {
	f := newFake()
	o := lockedOpts(t, f)
	m := New(o)
	m.Apply(50, 50)
	path := filepath.Join(o.LockDir, m.Slice())
	other, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal("fichier de verrou absent après Apply :", err)
	}
	defer other.Close()
	if syscall.Flock(int(other.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
		t.Fatal("le verrou n'est pas tenu")
	}
	m.Stop()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("le fichier de verrou reste après Stop :", err)
	}
	m.Stop() // idempotent
}

func TestSweep(t *testing.T) {
	f := newFake()
	o := lockedOpts(t, f)
	dead, held, populatedName := "newton-0123abcd.slice", "newton-0123abce.slice", "newton-0123abcf.slice"
	for _, n := range []string{dead, populatedName, "newton-essai7.slice", "newton.slice", "newton-0123abcd-r1-89abcdef.slice"} {
		freeLock(t, o.LockDir, n)
	}
	holdLock(t, o.LockDir, held)
	setEvents(t, o, dead, "populated 0\nfrozen 0\n")
	setEvents(t, o, held, "populated 0\n")
	setEvents(t, o, populatedName, "populated 1\n")
	m := New(o)
	m.Sweep()
	c := strings.Join(f.got()[1:], "\n")
	want := "systemctl --user stop " + dead + "\nsystemctl --user revert " + dead
	if c != want+"\nsystemctl --user stop newton-0123abcd-r1-89abcdef.slice\nsystemctl --user revert newton-0123abcd-r1-89abcdef.slice" &&
		c != "systemctl --user stop newton-0123abcd-r1-89abcdef.slice\nsystemctl --user revert newton-0123abcd-r1-89abcdef.slice\n"+want {
		t.Fatalf("commandes inattendues :\n%s", c)
	}
	for n, exists := range map[string]bool{dead: false, held: true, populatedName: true, "newton-essai7.slice": true, "newton.slice": true} {
		if _, err := os.Stat(filepath.Join(o.LockDir, n)); (err == nil) != exists {
			t.Fatalf("%s : fichier présent = %v", n, err == nil)
		}
	}
}

func TestSweepNestedOnlyUnderParentRun(t *testing.T) {
	f := newFake()
	o := lockedOpts(t, f)
	o.ProcCgroup = "0::/user.slice/user@1.service/newton.slice/newton-abcd1234.slice/newton-abcd1234-r7.slice/run-x.scope\n"
	mine, sibling, top := "newton-abcd1234-r7-0123abcd.slice", "newton-abcd1234-r8-0123abcd.slice", "newton-0123abcd.slice"
	for _, n := range []string{mine, sibling, top} {
		freeLock(t, o.LockDir, n)
		setEvents(t, o, n, "populated 0\n")
	}
	New(o).Sweep()
	c := f.got()[1:]
	if len(c) != 2 || c[0] != "systemctl --user stop "+mine || c[1] != "systemctl --user revert "+mine {
		t.Fatalf("%v", c)
	}
}

func TestSweepDoesNothingWithoutCapOrLockDir(t *testing.T) {
	f := newFake()
	o := lockedOpts(t, f)
	freeLock(t, o.LockDir, "newton-0123abcd.slice")
	setEvents(t, o, "newton-0123abcd.slice", "populated 0\n")
	o2 := o
	o2.LockDir = ""
	New(o2).Sweep()
	g := newFake()
	g.fail = func(string) error { return errors.New("pas de systemd") }
	o3 := o
	o3.Exec = g.exec
	New(o3).Sweep()
	if len(f.got()) != 1 || len(g.got()) != 1 { // seulement la détection
		t.Fatalf("%v %v", f.got(), g.got())
	}
}
