package main

import (
	"bufio"
	"bytes"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"newton/internal/store/storetest"
	"newton/internal/update"
)

// buildNewton construit le vrai exécutable, avec le commit et le dossier source donnés.
func buildVersion(t *testing.T, commit, sourceDir string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "newton")
	ldflags := "-X main.commit=" + commit + " -X main.sourceDir=" + sourceDir
	if out, err := exec.Command("go", "build", "-ldflags", ldflags, "-o", bin, "newton/cmd/newton").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	return bin
}

// freeAddr rend une adresse locale libre : le lanceur doit la connaître d'avance.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// syncBuffer reçoit la sortie d'un processus pendant que le test la lit.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type launcher struct {
	cmd  *exec.Cmd
	done chan int // code de sortie
	out  *syncBuffer
}

// startLauncher lance exe en mode lanceur et attend que Newton écoute.
// env adds variables ("NAME=value") to the environment of the launcher.
func startLauncher(t *testing.T, exe, data, addr string, env ...string) launcher {
	t.Helper()
	l := launcher{cmd: exec.Command(exe, "lanceur", "--data", data, "--addr", addr), done: make(chan int, 1), out: &syncBuffer{}}
	l.cmd.Stdout, l.cmd.Stderr = l.out, l.out
	l.cmd.WaitDelay = 2 * time.Second
	l.cmd.Env = append(os.Environ(), env...)
	startMu.Lock()
	defer startMu.Unlock()
	if err := l.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		l.cmd.Wait()
		l.done <- l.cmd.ProcessState.ExitCode()
	}()
	t.Cleanup(func() { l.cmd.Process.Signal(syscall.SIGTERM) })
	waitUntil(t, "Newton écoute", func() bool { return strings.Contains(l.out.String(), "Newton écoute") })
	return l
}

func (l launcher) exit(t *testing.T) int {
	t.Helper()
	select {
	case code := <-l.done:
		return code
	case <-time.After(30 * time.Second):
		t.Fatal("le lanceur ne s'arrête pas :", l.out.String())
		return 0
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("délai dépassé :", what)
		}
	}
}

// children rend les processus dont le parent est pid.
func children(pid int) (out []int) {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, path := range stats {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		fields := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
		if len(fields) > 1 && fields[1] == strconv.Itoa(pid) && fields[0] != "Z" {
			n, _ := strconv.Atoi(filepath.Base(filepath.Dir(path)))
			out = append(out, n)
		}
	}
	return out
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestInstallerAndVersion(t *testing.T) {
	t.Parallel()
	exe := buildVersion(t, "abc1234", "/nulle/part")
	if out, err := exec.Command(exe, "version").Output(); err != nil || strings.TrimSpace(string(out)) != "abc1234" {
		t.Fatal(string(out), err)
	}
	data := t.TempDir()
	// Sans installation, le lanceur dit quoi faire.
	out, err := exec.Command(exe, "lanceur", "--data", data).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "newton installer") {
		t.Fatal(string(out), err)
	}
	out, err = exec.Command(exe, "installer", "--data", data).CombinedOutput()
	d := update.DirOf(data)
	if err != nil || d.Current() != "abc1234" || !strings.Contains(string(out), "ExecStart="+d.Link()+" lanceur") {
		t.Fatal(string(out), d.Current(), err)
	}
	if fi, _ := os.Stat(d.Exe("abc1234")); fi.Mode().Perm() != 0o700 {
		t.Fatal(fi.Mode())
	}

	refused := func(what, want string, cmd *exec.Cmd) {
		t.Helper()
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), want) {
			t.Fatal(what, string(out), err)
		}
	}
	refused("sans commit", "make build", exec.Command(buildVersion(t, "", ""), "installer", "--data", t.TempDir()))
	refused("--test", "test", exec.Command(exe, "installer", "--test", "--data", t.TempDir()))
	l := startLauncher(t, d.Link(), data, freeAddr(t))
	refused("lanceur en marche", "lanceur", exec.Command(exe, "installer", "--data", data))
	refused("second lanceur", "lanceur", exec.Command(d.Link(), "lanceur", "--data", data, "--addr", freeAddr(t)))
	l.cmd.Process.Signal(syscall.SIGTERM)
	if code := l.exit(t); code != 0 {
		t.Fatal(code, l.out.String())
	}
}

// installed rend un dossier de données avec une version installée et un projet prêt à faire partir un agent.
func installed(t *testing.T) (data string) {
	t.Helper()
	data = t.TempDir()
	exe := buildVersion(t, "abc1234", "")
	if out, err := exec.Command(exe, "installer", "--data", data).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	return data
}

// Arrêter le service arrête Newton et ses agents, puis libère le verrou.
func TestStoppingTheLauncherStopsNewtonAndAgents(t *testing.T) {
	t.Parallel()
	data := installed(t)
	pidFile := filepath.Join(t.TempDir(), "agent.pid")
	dir := scripts(t)
	os.WriteFile(filepath.Join(dir, "analyste.sh"), []byte("echo $$ > "+pidFile+"\nexec sleep 120\n"), 0o644)
	addr := freeAddr(t)
	l := startLauncher(t, update.DirOf(data).Link(), data, addr, "FAKECLAUDE_SCRIPT_DIR="+dir,
		"NEWTON_CLAUDE_BIN="+buildFake(t), "NEWTON_DOCKER_SOCK="+filepath.Join(t.TempDir(), "absent.sock"))
	setup(t, "http://"+addr)
	post(t, "http://"+addr, "/projets/1/tickets", url.Values{"kind": {"feature"}, "title": {"A"}, "description": {"d"}})
	var agent int
	waitUntil(t, "agent lancé", func() bool {
		b, _ := os.ReadFile(pidFile)
		agent, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return agent > 0
	})
	newton := children(l.cmd.Process.Pid)
	if len(newton) != 1 {
		t.Fatal(newton)
	}
	l.cmd.Process.Signal(syscall.SIGTERM)
	if code := l.exit(t); code != 0 {
		t.Fatal(code, l.out.String())
	}
	if alive(newton[0]) || alive(agent) {
		t.Fatal("Newton ou son agent survit")
	}
	unlock, err := lockDataDir(data)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

// Un plantage hors mise à jour fait sortir le lanceur avec un code non nul : systemd relance la même version.
func TestCrashExitsTheLauncher(t *testing.T) {
	t.Parallel()
	data := installed(t)
	addr := freeAddr(t)
	d := update.DirOf(data)
	l := startLauncher(t, d.Link(), data, addr)
	newton := children(l.cmd.Process.Pid)
	if len(newton) != 1 {
		t.Fatal(newton)
	}
	syscall.Kill(newton[0], syscall.SIGKILL)
	if code := l.exit(t); code == 0 {
		t.Fatal("code nul après un plantage")
	}
	l = startLauncher(t, d.Link(), data, addr)
	if !strings.Contains(get(t, "http://"+addr+"/controle"), `"commit":"abc1234"`) || d.Current() != "abc1234" {
		t.Fatal("la même version doit repartir")
	}
	l.cmd.Process.Signal(syscall.SIGTERM)
	l.exit(t)
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, ok, _ := st.LastUpdate(); ok {
		t.Fatal("un retour arrière a été enregistré")
	}
}

// Newton survit à la disparition brutale de son lanceur le temps de s'arrêter proprement, et ne lui survit pas.
func TestNewtonStopsWhenTheLauncherDies(t *testing.T) {
	t.Parallel()
	data := installed(t)
	l := startLauncher(t, update.DirOf(data).Link(), data, freeAddr(t))
	newton := children(l.cmd.Process.Pid)
	if len(newton) != 1 {
		t.Fatal(newton)
	}
	l.cmd.Process.Kill()
	waitUntil(t, "Newton arrêté", func() bool { return !alive(newton[0]) })
}

// Lancé avec --test, le lanceur se remplace par l'instance de test, sans rien gérer.
func TestLauncherInTestModeIsPlainServe(t *testing.T) {
	t.Parallel()
	exe := buildVersion(t, "abc1234", "")
	cmd := exec.Command(exe, "lanceur", "--test", "--addr", "127.0.0.1:0")
	cmd.Env = append(os.Environ(), "TMPDIR="+t.TempDir())
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	startMu.Lock()
	unlock := sync.OnceFunc(startMu.Unlock) // held until the instance answers
	defer unlock()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Signal(syscall.SIGTERM); cmd.Wait() }()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(line, err)
	}
	addr := regexp.MustCompile(`http://\S+`).FindString(line)
	if got := children(cmd.Process.Pid); len(got) != 0 {
		t.Fatal("le lanceur de test a un fils", got)
	}
	if addr == "" || !strings.Contains(get(t, addr+"/reglages"), "Instance de test") {
		t.Fatal(line)
	}
	unlock()
}
