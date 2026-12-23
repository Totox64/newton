package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/config"
	"newton/internal/quota"
	"newton/internal/store/storetest"
)

// Sans systemd utilisateur (systemctl en échec, comme en CI), Newton démarre et un agent factice s'exécute
// jusqu'au bout : sans plafond, comme avant.
func TestStartsAndRunsWithoutSystemd(t *testing.T) {
	// Not parallel: the test changes the environment of the process.
	fake := buildFake(t) // avant de changer le PATH : go doit rester trouvable
	bin := t.TempDir()
	writeExec(t, filepath.Join(bin, "systemctl"), "#!/bin/sh\necho 'Failed to connect to bus' >&2\nexit 1\n")
	writeExec(t, filepath.Join(bin, "systemd-run"), "#!/bin/sh\nexit 1\n")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", scripts(t))
	base := serve(t, config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: fake})
	setup(t, base)
	post(t, base, "/projets/1/autonome", url.Values{"on": {"1"}})
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"bug"}, "title": {"Total faux"}, "description": {"d"}})
	waitState(t, base, `"step":"termine"`)
}

// Critère 6 : pendant qu'une commande d'agent sature le CPU et la mémoire du groupe plafonné, le serveur Newton
// (hors du groupe) répond.
func TestRealCapServerStaysResponsive(t *testing.T) {
	// Not parallel: TestRealCap: it loads the machine.
	data := t.TempDir()
	if m := quota.Detect(data); !m.Status().Applied {
		t.Skipf("plafond impossible sur cette machine : %s", m.Status().Reason)
	}
	// Part minimale (10 % du CPU et de la RAM) : la saturation arrive vite.
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.SetMachineShare(10, 10)
	st.Close()
	dir := scripts(t)
	marker := filepath.Join(t.TempDir(), "sature")
	// La demande est calculée d'après la limite réelle (10 % de la RAM) : environ 70 % de celle-ci, tenue par tail.
	hold := int64(quota.Detect(data).Status().MemTotal/10) * 7 / 10 >> 20
	// La mémoire d'abord : un fichier de /dev/shm écrit en gros blocs (coût CPU négligeable, donc indépendant du
	// plafond CPU du groupe), compté dans la mémoire du groupe. Les boucles qui saturent le CPU ne démarrent
	// qu'une fois la mémoire tenue (dd est synchrone).
	shm := filepath.Join("/dev/shm", fmt.Sprintf("newton-essai-%d-%d", os.Getpid(), time.Now().UnixNano()))
	t.Cleanup(func() { os.Remove(shm) })
	os.WriteFile(filepath.Join(dir, "analyste.sh"), []byte(fmt.Sprintf(`dd if=/dev/zero of=%s bs=1M count=%d 2>/dev/null
for i in 1 2 3 4 5 6 7 8; do (while :; do :; done) & done
sleep 1
touch `, shm, hold)+marker+`
sleep 5
kill $(jobs -p) 2>/dev/null
rm -f `+shm+`
`), 0o644)
	t.Setenv("FAKECLAUDE_SCRIPT_DIR", dir)
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t)})
	setup(t, base)
	post(t, base, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"Filtre"}, "description": {"d"}})
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("l'agent n'a pas saturé le groupe")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// La saturation est réelle : le groupe de l'instance occupe de la mémoire et du CPU.
	cgSelf, _ := os.ReadFile("/proc/self/cgroup")
	slice := quota.SliceName(string(cgSelf), data)
	usage := func() (mem, cpu int64) {
		out, err := exec.Command("systemctl", "--user", "show", "-p", "MemoryCurrent", "-p", "CPUUsageNSec", slice).Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(l, "MemoryCurrent="); ok {
				mem, _ = strconv.ParseInt(v, 10, 64)
			}
			if v, ok := strings.CutPrefix(l, "CPUUsageNSec="); ok {
				cpu, _ = strconv.ParseInt(v, 10, 64)
			}
		}
		return
	}
	mem1, cpu1 := usage()
	t0 := time.Now()
	client := &http.Client{Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var worst time.Duration
	for i := 0; i < 10; i++ {
		start := time.Now()
		r, err := client.Get(base + "/")
		if err != nil {
			t.Fatalf("la page d'accueil ne répond plus : %v", err)
		}
		r.Body.Close()
		worst = max(worst, time.Since(start))
		time.Sleep(100 * time.Millisecond)
	}
	if worst > time.Second {
		t.Fatalf("réponse en %s", worst)
	}
	mem2, cpu2 := usage()
	window := time.Since(t0)
	t.Logf("groupe %s : mémoire %d Mo, CPU %d ms pendant les requêtes", slice, mem2>>20, (cpu2-cpu1)/1e6)
	// Seuils relatifs à la part (10 %) : la machine d'essai peut être petite (CI).
	gs := quota.Detect(data).Status()
	minMem := int64(gs.MemTotal/10) / 2
	minCPU := int64(float64(gs.NCPU) * 0.10 * float64(window) * 0.4)
	if max(mem1, mem2) < minMem || cpu2-cpu1 < minCPU {
		t.Fatalf("le groupe n'est pas saturé : mémoire %d Mo, CPU %d ms", max(mem1, mem2)>>20, (cpu2-cpu1)/1e6)
	}
	// Le serveur n'est dans aucune slice de l'instance.
	if strings.Contains(string(cgSelf), "/"+slice) || strings.Contains(string(cgSelf), strings.TrimSuffix(slice, ".slice")+"-") {
		t.Fatalf("le serveur est dans le groupe plafonné : %s", cgSelf)
	}
	waitState(t, base, `"step":"specification"`)
}

// Critères 4, 21 : sans plafond posable, les réglages le disent avec la raison ; le réglage se modifie, est enregistré
// et survit au redémarrage de Newton.
func TestMachineShareWithoutSystemdAndRestart(t *testing.T) {
	// Not parallel: the test changes the environment of the process.
	fake := buildFake(t)
	bin := t.TempDir()
	writeExec(t, filepath.Join(bin, "systemctl"), "#!/bin/sh\nexit 1\n")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	data := t.TempDir()
	cfg := config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: fake}
	base, stop := start(t, cfg)
	page := get(t, base+"/reglages")
	for _, want := range []string{"plafond non appliqué", "systemd utilisateur absent", `value="50"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("manque %q", want)
		}
	}
	post(t, base, "/reglages/part-machine", url.Values{"cpu": {"30"}, "ram": {"40"}})
	stop()
	base, _ = start(t, cfg)
	page = get(t, base+"/reglages")
	if !strings.Contains(page, `value="30"`) || !strings.Contains(page, `value="40"`) {
		t.Fatal("réglage perdu au redémarrage")
	}
}

// Critère 11, de bout en bout : un changement de part pose les nouvelles limites sur le groupe de l'instance qui
// tourne, sans redémarrage.
func TestRealCapShareChangeAppliesLive(t *testing.T) {
	// Not parallel: TestRealCap: it loads the machine.
	data := t.TempDir()
	m := quota.Detect(data)
	if st := m.Status(); !st.Applied {
		t.Skipf("plafond impossible sur cette machine : %s", st.Reason)
	}
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t)})
	if page := get(t, base+"/reglages"); !strings.Contains(page, "plafond appliqué") {
		t.Fatal("plafond appliqué attendu")
	}
	st := m.Status()
	read := func() string {
		cg, _ := os.ReadFile("/proc/self/cgroup")
		slice := quota.SliceName(string(cg), data)
		out, err := exec.Command("systemctl", "--user", "show", "-p", "MemoryMax", "-p", "CPUQuotaPerSecUSec", slice).Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	check := func(cpuPct, ramPct int) {
		out := read()
		want := int64(st.MemTotal / 100 * uint64(ramPct))
		var got int64 = -1
		for _, l := range strings.Split(out, "\n") {
			if v, ok := strings.CutPrefix(l, "MemoryMax="); ok {
				got, _ = strconv.ParseInt(v, 10, 64)
			}
		}
		// systemd arrondit à la page.
		if d := got - want; d < -4096 || d > 4096 {
			t.Fatalf("MemoryMax attendu ~%d : %s", want, out)
		}
		// systemd écrit la durée en « 500ms », « 1s » ou « 2.4s » selon la valeur.
		var gotCPU float64 = -1
		for _, l := range strings.Split(out, "\n") {
			if v, ok := strings.CutPrefix(l, "CPUQuotaPerSecUSec="); ok {
				if d, err := time.ParseDuration(strings.ReplaceAll(v, "us", "µs")); err == nil {
					gotCPU = d.Seconds()
				}
			}
		}
		if wantCPU := float64(cpuPct*st.NCPU) / 100; gotCPU < wantCPU-0.001 || gotCPU > wantCPU+0.001 {
			t.Fatalf("CPUQuota attendu %gs : %s", wantCPU, out)
		}
	}
	post(t, base, "/reglages/part-machine", url.Values{"cpu": {"25"}, "ram": {"35"}})
	check(25, 35)
	post(t, base, "/reglages/part-machine", url.Values{"cpu": {"50"}, "ram": {"70"}})
	check(50, 70)
}

// sliceActive dit si systemd connaît le groupe comme actif.
func sliceActive(t *testing.T, name string) bool {
	t.Helper()
	out, _ := exec.Command("systemctl", "--user", "show", "-p", "ActiveState", "--value", name).Output()
	return strings.TrimSpace(string(out)) == "active"
}

func requireRealCap(t *testing.T) {
	t.Helper()
	if m := quota.Detect(t.TempDir()); !m.Status().Applied {
		t.Skipf("plafond impossible sur cette machine : %s", m.Status().Reason)
	}
}

func sliceOf(data string) string {
	cg, _ := os.ReadFile("/proc/self/cgroup")
	return quota.SliceName(string(cg), data)
}

// Un démarrage qui échoue après la pose du plafond (adresse prise) ne laisse pas le groupe de l'instance.
func TestRealCapFailedStartLeavesNoGroup(t *testing.T) {
	// Not parallel: TestRealCap: it loads the machine.
	requireRealCap(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	data := t.TempDir()
	if err := run(context.Background(), config.Config{DataDir: data, Addr: ln.Addr().String(), ClaudeBin: "claude"}, make(chan string, 1)); err == nil {
		t.Fatal("erreur attendue quand l'adresse est déjà prise")
	}
	if sliceActive(t, sliceOf(data)) {
		t.Fatalf("le groupe %s reste après l'échec du démarrage", sliceOf(data))
	}
}

// Le groupe d'une instance de test tuée net (SIGKILL) est retiré au démarrage d'une autre instance, même sur un
// autre dossier de données.
func TestRealCapKilledTestInstanceGroupIsSwept(t *testing.T) {
	// Not parallel: TestRealCap: it loads the machine.
	requireRealCap(t)
	cmd := exec.Command(buildNewton(t), "serve", "--test", "--addr", "127.0.0.1:0")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	startMu.Lock()
	unlock := sync.OnceFunc(startMu.Unlock)
	defer unlock()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	baseCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if addr, ok := strings.CutPrefix(sc.Text(), "Newton écoute sur "); ok {
				baseCh <- addr
			}
		}
	}()
	dataCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if rest, ok := strings.CutPrefix(sc.Text(), "Instance de test : données dans "); ok {
				dataCh <- strings.SplitN(rest, ",", 2)[0]
			}
		}
	}()
	var data string
	select {
	case data = <-dataCh:
	case <-time.After(20 * time.Second):
		t.Fatal("l'instance de test ne dit pas son dossier de données")
	}
	var base string
	select {
	case base = <-baseCh:
	case <-time.After(20 * time.Second):
		t.Fatal("l'instance de test ne dit pas son adresse")
	}
	unlock()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if r, err := http.Get(base + "/healthz"); err == nil {
			r.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("l'instance de test ne répond pas")
		}
		time.Sleep(50 * time.Millisecond)
	}
	slice := sliceOf(data)
	if !sliceActive(t, slice) {
		t.Fatalf("le groupe %s devrait exister", slice)
	}
	cmd.Process.Kill()
	cmd.Wait()
	_, stop := start(t, config.Config{Test: true, TempData: true, DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: buildFake(t)})
	stop()
	if sliceActive(t, slice) {
		systemctl := exec.Command("systemctl", "--user", "stop", slice)
		systemctl.Run()
		t.Fatalf("le groupe %s de l'instance tuée reste", slice)
	}
}

// Une instance vivante et au repos (groupe vide) garde son groupe et ses limites quand une autre instance
// démarre puis s'arrête.
func TestRealCapIdleInstanceKeepsGroup(t *testing.T) {
	// Not parallel: TestRealCap: it loads the machine.
	requireRealCap(t)
	dataA := t.TempDir()
	a := serve(t, config.Config{DataDir: dataA, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t)})
	post(t, a, "/reglages/part-machine", url.Values{"cpu": {"30"}, "ram": {"40"}})
	slice := sliceOf(dataA)
	props := func() string {
		out, err := exec.Command("systemctl", "--user", "show", "-p", "CPUQuotaPerSecUSec", "-p", "MemoryMax", slice).Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	before := props()
	if !strings.Contains(before, "MemoryMax=") || strings.Contains(before, "MemoryMax=infinity") {
		t.Fatalf("limites non posées : %s", before)
	}
	_, stopB := start(t, config.Config{DataDir: t.TempDir(), Addr: "127.0.0.1:0", ClaudeBin: buildFake(t)})
	stopB()
	if after := props(); after != before {
		t.Fatalf("limites changées :\navant %s\naprès %s", before, after)
	}
	if !sliceActive(t, slice) {
		t.Fatal("le groupe de l'instance vivante a disparu")
	}
}
