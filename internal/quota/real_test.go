package quota

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Ces tests utilisent le vrai systemd utilisateur et les vrais cgroups : ils se sautent d'eux-mêmes, avec la
// raison donnée par Detect, sur une machine qui ne permet pas le plafond (CI comprise).

// requireCap rend un gestionnaire sur un dossier de données temporaire, ou saute le test.
func requireCap(t *testing.T) *Manager {
	t.Helper()
	m := Detect(t.TempDir())
	if st := m.Status(); !st.Applied {
		t.Skipf("plafond impossible sur cette machine : %s", st.Reason)
	}
	t.Cleanup(m.Stop)
	return m
}

// setProps pose des propriétés brutes sur la slice de l'instance, comme le fait Apply.
func setProps(t *testing.T, m *Manager, props ...string) {
	t.Helper()
	if err := m.ctl(append([]string{"set-property", "--runtime", m.instance}, props...)...); err != nil {
		t.Fatal(err)
	}
}

// helper prépare la relance du binaire de test comme aide, dans la slice donnée.
func helper(m *Manager, slice, mode string, args ...string) *exec.Cmd {
	argv := append(m.Wrap(slice), os.Args[0], "-test.run=^TestHelperProcess$")
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "QUOTA_HELPER="+mode, "QUOTA_ARGS="+strings.Join(args, " "))
	return cmd
}

// cpuUsed rend le temps CPU du fil d'exécution courant, mesuré par l'ordonnanceur (schedstat) : getrusage est
// échantillonné sur les ticks et se trompe sous charge. À appeler depuis un fil verrouillé.
func cpuUsed() time.Duration {
	b, err := os.ReadFile("/proc/thread-self/schedstat")
	if err != nil {
		var ru syscall.Rusage
		syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
		return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	}
	n, _ := strconv.ParseInt(strings.Fields(string(b))[0], 10, 64)
	return time.Duration(n)
}

// TestHelperProcess est le programme lancé dans le groupe plafonné : il n'a d'effet que relancé par ces tests.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("QUOTA_HELPER")
	if mode == "" {
		t.Skip("aide : lancée par les autres tests")
	}
	args := strings.Fields(os.Getenv("QUOTA_ARGS"))
	num := func(i int) int { n, _ := strconv.Atoi(args[i]); return n }
	switch mode {
	case "cgroup":
		// Son cgroup, celui d'un petit-enfant détaché (setsid), puis un détaché qui survit à la commande.
		b, _ := os.ReadFile("/proc/self/cgroup")
		fmt.Printf("SELF %s", b)
		out, _ := exec.Command("setsid", "cat", "/proc/self/cgroup").Output()
		fmt.Printf("DETACHED %s", out)
		cmd := exec.Command("setsid", "nohup", "sleep", "300")
		cmd.Stdout, cmd.Stderr = nil, nil
		cmd.Start()
	case "alloc": // occupe N Mo puis les tient 30 s ; annonce READY quand c'est fait
		mem := make([]byte, num(0)<<20)
		for i := 0; i < len(mem); i += 4096 {
			mem[i] = 1
		}
		fmt.Println("READY")
		time.Sleep(30 * time.Second)
		fmt.Println(mem[0])
	case "allocgrow": // comme alloc, puis continue d'allouer : toute charge au-delà d'une limite baissée déclenche l'arrêt
		mem := make([][]byte, 0, 1024)
		for i := 0; i < num(0)/4; i++ {
			b := make([]byte, 4<<20)
			for j := 0; j < len(b); j += 4096 {
				b[j] = 1
			}
			mem = append(mem, b)
		}
		fmt.Println("READY")
		for i := 0; i < 300; i++ {
			b := make([]byte, 2<<20)
			for j := 0; j < len(b); j += 4096 {
				b[j] = 1
			}
			mem = append(mem, b)
			time.Sleep(100 * time.Millisecond)
		}
		fmt.Println(len(mem))
	case "spin": // consomme N ms de temps CPU
		runtime.LockOSThread()
		for cpuUsed() < time.Duration(num(0))*time.Millisecond {
		}
	case "nested": // une instance dans l'instance : son groupe doit être sous celui de l'exécution parente
		m := Detect(args[0])
		if err := m.Apply(50, 50); err != nil {
			fmt.Println("ERR", err)
			os.Exit(1)
		}
		slice, err := m.StartRun(1)
		if err != nil {
			fmt.Println("ERR", err)
			os.Exit(1)
		}
		fmt.Println("INSTANCE", m.instance)
		out, _ := exec.Command(m.Wrap(slice)[0], append(m.Wrap(slice)[1:], "cat", "/proc/self/cgroup")...).Output()
		fmt.Printf("INNER %s", out)
		m.FinishRun(slice)
		m.Stop()
	}
	os.Exit(0)
}

// procs liste les processus de la slice et de ses sous-groupes (les scopes), un par ligne.
func procs(m *Manager, slice string) string {
	var out []string
	filepath.WalkDir(filepath.Join(m.root, SlicePath(slice)), func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Name() == "cgroup.procs" {
			if b, _ := os.ReadFile(path); len(bytes.TrimSpace(b)) > 0 {
				out = append(out, strings.TrimSpace(string(b)))
			}
		}
		return nil
	})
	return strings.Join(out, "\n")
}

// Critères 5, 6 et 23 : tout ce que l'exécution lance est dans sa slice, même détaché ; le test lui-même n'y est pas ;
// à la fin de l'exécution, rien ne reste.
func TestCapCgroupMembershipAndCleanup(t *testing.T) {
	m := requireCap(t)
	if err := m.Apply(50, 50); err != nil {
		t.Fatal(err)
	}
	slice, err := m.StartRun(1)
	if err != nil {
		t.Fatal(err)
	}
	out, err := helper(m, slice, "cgroup").Output()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var self, detached string
	for _, l := range lines {
		if v, ok := strings.CutPrefix(l, "SELF "); ok {
			self = v
		}
		if v, ok := strings.CutPrefix(l, "DETACHED "); ok {
			detached = v
		}
	}
	for name, cg := range map[string]string{"commande": self, "détaché": detached} {
		if !strings.Contains(cg, "/"+slice+"/") {
			t.Fatalf("%s hors de %s : %q (sortie %q)", name, slice, cg, out)
		}
	}
	// Critère 6 : le processus de test (comme le serveur Newton) n'est dans aucune slice de l'instance.
	if b, _ := os.ReadFile("/proc/self/cgroup"); strings.Contains(string(b), m.instance) {
		t.Fatalf("le test est dans le groupe plafonné : %s", b)
	}
	// Le détaché (setsid nohup sleep) tourne encore, dans la slice.
	deadline := time.Now().Add(3 * time.Second)
	for procs(m, slice) == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if procs(m, slice) == "" {
		t.Fatal("le processus détaché devrait tourner dans la slice")
	}
	m.FinishRun(slice)
	if left := procs(m, slice); left != "" {
		t.Fatalf("il reste des processus après la fin de l'exécution : %s", left)
	}
}

// Critère 23, arrêt de Newton : Reset (comme Stop) arrête tout ce que les exécutions ont laissé.
func TestCapResetKillsEverything(t *testing.T) {
	m := requireCap(t)
	m.Apply(50, 50)
	slice, _ := m.StartRun(2)
	if out, err := helper(m, slice, "cgroup").Output(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	deadline := time.Now().Add(3 * time.Second)
	for procs(m, slice) == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if procs(m, slice) == "" {
		t.Fatal("rien ne tourne dans la slice")
	}
	m.Reset()
	if left := procs(m, slice); left != "" {
		t.Fatalf("processus restants après Reset : %s", left)
	}
}

// Critère 7 : une commande qui demande bien plus que le plafond est tuée par le système, sans swap.
func TestCapMemoryKill(t *testing.T) {
	m := requireCap(t)
	m.Apply(50, 50)
	setProps(t, m, "MemoryMax=200M", "MemorySwapMax=0")
	slice, _ := m.StartRun(3)
	err := helper(m, slice, "alloc", "600").Run()
	if err == nil {
		t.Fatal("la commande aurait dû être tuée")
	}
	if n := m.FinishRun(slice); n < 1 {
		t.Fatalf("oom_kill = %d, attendu au moins 1 (erreur de la commande : %v)", n, err)
	}
}

// Critère 8 : sous 50 % d'un cœur, 600 ms de CPU s'étalent sur plus d'une seconde.
func TestCapCPUQuota(t *testing.T) {
	m := requireCap(t)
	m.Apply(50, 50)
	setProps(t, m, "CPUQuota=50%")
	slice, _ := m.StartRun(4)
	defer m.FinishRun(slice)
	start := time.Now()
	if out, err := helper(m, slice, "spin", "600").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if d := time.Since(start); d < time.Second {
		t.Fatalf("600 ms de CPU en %s sous 50 %% d'un cœur", d)
	}
}

// Critère 9 : le plafond est commun à toutes les exécutions : deux fois 300 ms de CPU sous 50 % durent plus d'une seconde.
func TestCapSharedBetweenRuns(t *testing.T) {
	m := requireCap(t)
	m.Apply(50, 50)
	setProps(t, m, "CPUQuota=50%")
	a, _ := m.StartRun(5)
	b, _ := m.StartRun(6)
	defer m.FinishRun(a)
	defer m.FinishRun(b)
	start := time.Now()
	ca, cb := helper(m, a, "spin", "300"), helper(m, b, "spin", "300")
	if err := ca.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cb.Start(); err != nil {
		t.Fatal(err)
	}
	ca.Wait()
	cb.Wait()
	if d := time.Since(start); d < time.Second {
		t.Fatalf("2 × 300 ms de CPU en %s sous 50 %% d'un cœur", d)
	}
}

func memoryMax(m *Manager) string {
	b, _ := os.ReadFile(filepath.Join(m.root, SlicePath(m.instance), "memory.max"))
	return strings.TrimSpace(string(b))
}

// Critère 11 : un changement de part s'applique au groupe déjà existant, sans redémarrage, et une exécution en cours
// y est soumise.
func TestCapApplyChangesLiveGroup(t *testing.T) {
	m := requireCap(t)
	st := m.Status()
	if err := m.Apply(50, 50); err != nil {
		t.Fatal(err)
	}
	// Le noyau arrondit la limite mémoire à la page.
	want := func(pct int) string {
		n, _ := strconv.ParseUint(strings.TrimPrefix(Limits(50, pct, st.NCPU, st.MemTotal)[1], "MemoryMax="), 10, 64)
		return strconv.FormatUint(n/4096*4096, 10)
	}
	if got := memoryMax(m); got != want(50) {
		t.Fatalf("memory.max = %s, attendu %s", got, want(50))
	}
	if err := m.Apply(50, 20); err != nil {
		t.Fatal(err)
	}
	if got := memoryMax(m); got != want(20) {
		t.Fatalf("memory.max = %s après la baisse, attendu %s", got, want(20))
	}
	if cpu, err := os.ReadFile(filepath.Join(m.root, SlicePath(m.instance), "cpu.max")); err != nil ||
		!strings.HasPrefix(string(cpu), fmt.Sprintf("%d ", 50*st.NCPU*1000)) {
		t.Fatalf("cpu.max = %q %v", cpu, err)
	}
	// Une exécution en cours : le groupe qui la contient reçoit la nouvelle limite et la tue.
	slice, _ := m.StartRun(7)
	cmd := helper(m, slice, "allocgrow", "300")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ready := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(pipe)
		for sc.Scan() {
			if sc.Text() == "READY" {
				ready <- true
				return
			}
		}
		ready <- false
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("l'aide s'est arrêtée avant d'avoir fini d'allouer")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("l'aide n'a pas fini d'allouer")
	}
	setProps(t, m, "MemoryMax=100M")
	if err := cmd.Wait(); err == nil {
		t.Fatal("l'exécution en cours aurait dû être tuée après la baisse")
	}
	if n := m.FinishRun(slice); n < 1 {
		t.Fatalf("oom_kill = %d", n)
	}
}

// Critère 25 : une instance lancée par un agent s'imbrique dans le groupe de l'exécution qui l'a lancée.
func TestCapNestedInstance(t *testing.T) {
	m := requireCap(t)
	m.Apply(50, 50)
	slice, _ := m.StartRun(8)
	defer m.FinishRun(slice)
	out, err := helper(m, slice, "nested", t.TempDir()).CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	var inst, inner string
	for _, l := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(l, "INSTANCE "); ok {
			inst = v
		}
		if v, ok := strings.CutPrefix(l, "INNER "); ok {
			inner = v
		}
	}
	if !strings.HasPrefix(inst, strings.TrimSuffix(slice, ".slice")+"-") {
		t.Fatalf("slice de l'instance imbriquée %q hors de %q (sortie %s)", inst, slice, out)
	}
	if !strings.Contains(inner, "/"+m.instance+"/"+slice+"/"+inst+"/") {
		t.Fatalf("cgroup d'une commande de l'instance imbriquée : %q", inner)
	}
}

// Critère 10 : les mêmes essais, lancés dans un service systemd utilisateur comme newton.service.
func TestCapInUserService(t *testing.T) {
	if os.Getenv("QUOTA_IN_SERVICE") != "" {
		t.Skip("déjà dans le service")
	}
	requireCap(t)
	// The service does not see the /tmp of an agent, where go test builds: it runs a copy of the binary.
	dir, err := os.MkdirTemp(".", "ram-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	exe, err := filepath.Abs(filepath.Join(dir, "quota.test"))
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("systemd-run", "--user", "--wait", "--pipe", "--quiet", "--collect",
		"--setenv=QUOTA_IN_SERVICE=1", exe, "-test.run=^TestCap", "-test.v")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: TestCapMemoryKill") || strings.Contains(string(out), "--- SKIP: TestCapMemoryKill") {
		t.Fatalf("les essais n'ont pas tourné dans le service :\n%s", out)
	}
}

// Une commande tuée par le plafond mémoire n'arrête pas le reste de l'exécution : le processus qui l'a lancée
// continue (OOMPolicy=continue du scope).
func TestCapCommandKillDoesNotStopTheRest(t *testing.T) {
	m := requireCap(t)
	m.Apply(50, 50)
	setProps(t, m, "MemoryMax=200M", "MemorySwapMax=0")
	slice, _ := m.StartRun(11)
	argv := append(m.Wrap(slice), "sh", "-c", "head -c 600m /dev/zero | tail -n 1 > /dev/null; echo APRES")
	out, err := exec.Command(argv[0], argv[1:]...).Output()
	if err != nil || !strings.Contains(string(out), "APRES") {
		t.Fatalf("%v %q", err, out)
	}
	if n := m.FinishRun(slice); n < 1 {
		t.Fatalf("oom_kill = %d", n)
	}
}

// agentShell lance un faux CLI (un sh) par WrapAgent : il annonce son pid puis attend une ligne sur son entrée
// avant d'exécuter script. Rend le pid, l'entrée à fermer pour le libérer, et le processus.
//
// Avec alive, le script tourne dans un sh enfant et le faux CLI reste là 5 s de plus, comme le vrai CLI qui
// survit à ses commandes : le scope disparaît quand son dernier processus finit, et son groupe avec lui.
func agentShell(t *testing.T, m *Manager, slice, script string, alive bool) (int, *os.File, *exec.Cmd) {
	t.Helper()
	inner := `echo $$; read go; ` + script
	if alive {
		inner = `sh -c '` + strings.ReplaceAll(inner, `'`, `'\''`) + `'; sleep 5`
	}
	argv := append(m.WrapAgent(slice), "sh", "-c", inner)
	cmd := exec.Command(argv[0], argv[1:]...)
	r, w, _ := os.Pipe()
	cmd.Stdin = r
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r.Close()
	line, err := bufio.NewReader(pipe).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("première ligne du faux CLI : %q", line)
	}
	t.Cleanup(func() { w.Close(); cmd.Process.Kill(); cmd.Wait() })
	return pid, w, cmd
}

func release(w *os.File) { w.WriteString("go\n") }

// Le faux CLI lancé par WrapAgent est dans <scope>/agent, et garde son pid.
func TestCapAgentScopeLayout(t *testing.T) {
	m := requireCap(t)
	requireAgentScope(t, m)
	m.Apply(50, 50)
	slice, _ := m.StartRun(20)
	defer m.FinishRun(slice)
	pid, w, cmd := agentShell(t, m, slice, "exit 0", false)
	if cmd.Process.Pid != pid {
		t.Fatalf("le pid a changé : %d / %d", cmd.Process.Pid, pid)
	}
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if !strings.HasSuffix(strings.TrimSpace(string(b)), "/"+agentScope(slice)+"/agent") {
		t.Fatalf("cgroup : %s", b)
	}
	release(w)
}

// requireAgentScope saute le test si le scope délégué d'un agent ne permet pas de mesurer la mémoire.
func requireAgentScope(t *testing.T, m *Manager) {
	t.Helper()
	if ok, why := m.AgentScopeMemory(); !ok {
		t.Skipf("scope d'agent sans mesure de la mémoire sur cette machine : %s", why)
	}
}

func commandGroup(t *testing.T, m *Manager, slice string, pid int) *Group {
	t.Helper()
	g := m.CommandGroup(slice, "cmd-t")
	if err := g.Join(pid); err != nil {
		t.Fatal(err)
	}
	return g
}

// Critères 11 et 12 : le relevé couvre tous les processus de la commande.
func TestCapCommandGroupUsage(t *testing.T) {
	m := requireCap(t)
	requireAgentScope(t, m)
	m.Apply(50, 50)
	slice, _ := m.StartRun(21)
	defer m.FinishRun(slice)
	pid, w, _ := agentShell(t, m, slice, "head -c 220m /dev/zero | tr '\\0' a | tail -n 1 | wc -c >/dev/null", true)
	g := commandGroup(t, m, slice, pid)
	defer g.Remove()
	release(w)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	u, err := g.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if u.PeakBytes == nil || *u.PeakBytes < 200<<20 {
		t.Fatalf("pic de RAM : %v", u.PeakBytes)
	}
	if u.CPUMS == nil || *u.CPUMS <= 0 {
		t.Fatalf("temps CPU : %v", u.CPUMS)
	}
	if u.OOMKills == nil || *u.OOMKills != 0 {
		t.Fatalf("arrêts forcés : %v", u.OOMKills)
	}
}

// Critère 14 : une commande qui dépasse le plafond mémoire est tuée ; le groupe et l'exécution le comptent.
func TestCapCommandGroupOOM(t *testing.T) {
	m := requireCap(t)
	requireAgentScope(t, m)
	m.Apply(50, 50)
	setProps(t, m, "MemoryMax=200M", "MemorySwapMax=0")
	slice, _ := m.StartRun(22)
	pid, w, _ := agentShell(t, m, slice, "head -c 600m /dev/zero | tr '\\0' a | tail -n 1 | wc -c >/dev/null", true)
	g := commandGroup(t, m, slice, pid)
	defer g.Remove()
	release(w)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	u, err := g.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if u.OOMKills == nil || *u.OOMKills < 1 {
		t.Fatalf("arrêts forcés du groupe : %v", u.OOMKills)
	}
	if n := m.FinishRun(slice); n < 1 {
		t.Fatalf("oom_kill de l'exécution = %d", n)
	}
}

// Critère 16 : un processus détaché prolonge la mesure jusqu'à sa fin.
func TestCapCommandGroupBackground(t *testing.T) {
	m := requireCap(t)
	requireAgentScope(t, m)
	m.Apply(50, 50)
	slice, _ := m.StartRun(23)
	defer m.FinishRun(slice)
	pid, w, _ := agentShell(t, m, slice, "(setsid sleep 1 </dev/null >/dev/null 2>&1 &); exit 0", true)
	g := commandGroup(t, m, slice, pid)
	defer g.Remove()
	start := time.Now()
	release(w)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := g.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 900*time.Millisecond {
		t.Fatalf("la mesure s'est arrêtée à %s, avant la fin du processus détaché", d)
	}
}

// Kill stops every process of the command, even detached into another session, and nothing else.
func TestCapCommandGroupKill(t *testing.T) {
	m := requireCap(t)
	requireAgentScope(t, m)
	m.Apply(50, 50)
	slice, _ := m.StartRun(24)
	defer m.FinishRun(slice)
	pid, w, cmd := agentShell(t, m, slice, "setsid sleep 30 </dev/null >/dev/null 2>&1 & sleep 30", true)
	g := commandGroup(t, m, slice, pid)
	defer g.Remove()
	release(w)
	time.Sleep(300 * time.Millisecond)
	if err := g.Kill(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := g.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	// The fake CLI, outside the group, is still there.
	if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatal("le faux CLI a été arrêté :", err)
	}
}

// waitRAM reads the RAM of the group until ok accepts what it holds, and gives memory.current at that time.
func waitRAM(t *testing.T, g *Group, what string, ok func(ram, current int64) bool) {
	t.Helper()
	var ram, current int64
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(g.dir, "memory.current"))
		current, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		var read bool
		if ram, read = g.RAM(); read && ok(ram, current) {
			return
		}
	}
	t.Fatalf("%s : RAM %d, memory.current %d", what, ram, current)
}

// Allocated memory is seen by RAM, the file cache is not.
func TestCapCommandGroupRAM(t *testing.T) {
	m := requireCap(t)
	requireAgentScope(t, m)
	m.Apply(50, 50)
	// On disk: the pages of a tmpfs are not file cache.
	dir, err := os.MkdirTemp(".", "ram-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil || fs.Type == 0x01021994 {
		t.Skip("le dépôt est sur un tmpfs : pas de cache de fichiers à observer")
	}
	file, _ := filepath.Abs(filepath.Join(dir, "cache"))
	for i, c := range []struct {
		name, script string
		ok           func(ram, current int64) bool
	}{
		{"mémoire occupée", "QUOTA_HELPER=alloc QUOTA_ARGS=200 " + os.Args[0] + " -test.run=^TestHelperProcess$ >/dev/null",
			func(ram, _ int64) bool { return ram >= 200<<20 }},
		{"cache de fichiers", "dd if=/dev/zero of=" + file + " bs=1M count=200 conv=fsync 2>/dev/null; sleep 30",
			func(ram, current int64) bool { return current >= 180<<20 && ram < 100<<20 }},
	} {
		slice, _ := m.StartRun(int64(25 + i))
		pid, w, _ := agentShell(t, m, slice, c.script, true)
		g := commandGroup(t, m, slice, pid)
		release(w)
		waitRAM(t, g, c.name, c.ok)
		if err := g.Kill(); err != nil {
			t.Error(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		g.Wait(ctx)
		cancel()
		g.Remove()
		m.FinishRun(slice)
	}
}

func sliceActive(m *Manager, name string) bool {
	out, _ := exec.Command("systemctl", "--user", "show", "-p", "ActiveState", "--value", name).Output()
	return strings.TrimSpace(string(out)) == "active"
}

// Le groupe d'une instance morte qui contient encore un processus n'est pas retiré par le ménage d'une autre
// instance ; il l'est une fois vide.
func TestCapSweepSparesPopulatedGroup(t *testing.T) {
	m1 := requireCap(t)
	if err := m1.Apply(50, 50); err != nil {
		t.Fatal(err)
	}
	slice, err := m1.StartRun(1)
	if err != nil {
		t.Fatal(err)
	}
	argv := append(m1.Wrap(slice), "sleep", "300")
	sleeper := exec.Command(argv[0], argv[1:]...)
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sleeper.Process.Kill(); sleeper.Wait() })
	deadline := time.Now().Add(10 * time.Second)
	for procs(m1, m1.instance) == "" {
		if time.Now().After(deadline) {
			t.Fatal("l'aide n'est pas arrivée dans le groupe")
		}
		time.Sleep(50 * time.Millisecond)
	}
	m1.lock.Close() // m1 « meurt » sans arrêt propre : le noyau libère son verrou
	m2 := requireCap(t)
	m2.Sweep()
	if !sliceActive(m2, m1.instance) || procs(m1, m1.instance) == "" {
		t.Fatal("le groupe peuplé d'une instance morte a été retiré")
	}
	sleeper.Process.Kill()
	sleeper.Wait()
	for {
		if b, err := os.ReadFile(filepath.Join(m1.root, SlicePath(m1.instance), "cgroup.events")); err == nil && !populated(string(b)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("le groupe ne se vide pas")
		}
		time.Sleep(50 * time.Millisecond)
	}
	m2.Sweep()
	if sliceActive(m2, m1.instance) {
		t.Fatal("le groupe vide d'une instance morte reste")
	}
}
