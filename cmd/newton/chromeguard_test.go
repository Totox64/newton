package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// guardEnv turns the test binary into the browser guard (see TestMain).
const guardEnv = "NEWTON_CHROME_GUARD"

// browserCommand is exec.CommandContext for a test that starts Node or Chrome: the command runs under the guard,
// which leaves neither process nor temporary file of Chrome behind, however the command ends.
func browserCommand(t *testing.T, ctx context.Context, name string, args ...string) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, self, append([]string{name}, args...)...)
	cmd.Env = append(os.Environ(), guardEnv+"=1")
	// Ctrl-C must not reach the guard directly, and it needs to outlive its context to clean up: hence its own
	// group, SIGTERM instead of the default SIGKILL, and no WaitDelay.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	// Nothing is ever written: the pipe closes when the test process dies, whatever the cause.
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	return cmd
}

// runGuard runs the command args with a private temporary directory, then kills every process it left and
// removes that directory. It returns the exit code of the command, or 1 after an interruption or a failure.
func runGuard(args []string) int {
	os.Unsetenv(guardEnv)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	// Once the test is dead, writing a message would kill the guard before it has cleaned up.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	fail := func(what string, err error) int {
		fmt.Fprintf(os.Stderr, "gardien du navigateur : %s : %v\n", what, err)
		return 1
	}
	// Orphaned descendants are attached to the guard: it knows exactly the processes of this command.
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0); errno != 0 {
		return fail("adoption des orphelins", errno)
	}
	dir, err := os.MkdirTemp("", "newton-chrome-")
	if err != nil {
		return fail("dossier temporaire", err)
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "TMPDIR="+dir)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return fail("lancement", err)
	}
	orphaned := make(chan struct{})
	go func() {
		io.Copy(io.Discard, os.Stdin)
		close(orphaned)
	}()
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	code := 1
	select {
	case err := <-ended:
		if code = cmd.ProcessState.ExitCode(); code < 0 {
			code = fail("commande interrompue", err)
		}
	case <-stop:
		cmd.Process.Kill()
		<-ended
	case <-orphaned:
		cmd.Process.Kill()
		<-ended
	}
	if err := killDescendants(10 * time.Second); err != nil {
		code = fail("arrêt des processus", err)
	}
	if err := os.RemoveAll(dir); err != nil {
		code = fail("suppression du dossier temporaire", err)
	}
	return code
}

// prSetChildSubreaper is PR_SET_CHILD_SUBREAPER, absent from package syscall.
const prSetChildSubreaper = 36

// killDescendants kills the descendants of this process until none is left. Only ECHILD proves it.
func killDescendants(limit time.Duration) error {
	for end := time.Now().Add(limit); ; time.Sleep(10 * time.Millisecond) {
		for _, pid := range descendants(os.Getpid()) {
			syscall.Kill(pid, syscall.SIGKILL)
		}
		for {
			var status syscall.WaitStatus
			pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)
			if err == syscall.ECHILD {
				return nil
			}
			if pid <= 0 && err != syscall.EINTR {
				break
			}
		}
		if time.Now().After(end) {
			return fmt.Errorf("processus encore en vie après %s : %v", limit, descendants(os.Getpid()))
		}
	}
}

// descendants lists the processes below root, read in /proc/*/stat.
func descendants(root int) []int {
	children := map[int][]int{}
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		// The name, between parentheses, may contain spaces: the parent is the second field after it.
		fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
		if len(fields) < 2 {
			continue
		}
		if parent, err := strconv.Atoi(fields[1]); err == nil {
			children[parent] = append(children[parent], pid)
		}
	}
	pids := children[root]
	for i := 0; i < len(pids); i++ {
		pids = append(pids, children[pids[i]]...)
	}
	return pids
}

// guardTools returns Node and Chrome, or skips the test.
func guardTools(t *testing.T) (node, chrome string) {
	t.Helper()
	if testing.Short() {
		t.Skip("essai de navigateur sauté en mode court")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			return node, path
		}
	}
	t.Skip("Chrome absent")
	return "", ""
}

// shortTmp returns an empty temporary directory. Not t.TempDir(): Chrome limits the length of its socket path.
func shortTmp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ng")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// trial is a running testdata/chromeguard.mjs and what it has printed.
type trial struct {
	cmd    *exec.Cmd
	lines  *bufio.Scanner
	output strings.Builder
	values map[string]string
}

// startTrial starts cmd, which runs the trial script, with tmp as temporary directory.
func startTrial(t *testing.T, cmd *exec.Cmd, tmp string) *trial {
	t.Helper()
	cmd.Env = append(cmd.Environ(), "TMPDIR="+tmp)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return &trial{cmd: cmd, lines: bufio.NewScanner(stdout), values: map[string]string{}}
}

// until reads the output up to the line starting with key and returns the rest of that line.
func (r *trial) until(t *testing.T, key string) string {
	t.Helper()
	for r.lines.Scan() {
		line := r.lines.Text()
		r.output.WriteString(line + "\n")
		name, value, _ := strings.Cut(line, " ")
		r.values[name] = value
		if name == key {
			return value
		}
	}
	code := r.wait()
	if code == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	t.Fatalf("« %s » jamais affiché, code %d :\n%s", key, code, r.output.String())
	return ""
}

// wait reads the rest of the output and returns the exit code of the command, -1 when a signal killed it.
func (r *trial) wait() int {
	for r.lines.Scan() {
		r.output.WriteString(r.lines.Text() + "\n")
	}
	err := r.cmd.Wait()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	if err != nil {
		r.output.WriteString(err.Error() + "\n")
		return -1
	}
	return 0
}

// checkNothingLeft fails unless, within 10 s, tmp is empty, no process cites it and node is gone.
func checkNothingLeft(t *testing.T, tmp, nodePID string) {
	t.Helper()
	var files []string
	pids := 0
	node := false
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		entries, err := os.ReadDir(tmp)
		if err != nil {
			t.Fatal(err)
		}
		files = nil
		for _, e := range entries {
			files = append(files, e.Name())
		}
		pids = processesCiting(tmp)
		line, _ := os.ReadFile("/proc/" + nodePID + "/cmdline")
		node = bytes.Contains(line, []byte("chromeguard.mjs"))
		if len(files) == 0 && pids == 0 && !node {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("restes après 10 s : fichiers %v, processus %d, node en vie : %v", files, pids, node)
		}
	}
}

// Whatever way the script ends, neither process nor file of its Chrome remains.
func TestChromeGuard(t *testing.T) {
	t.Parallel()
	node, chrome := guardTools(t)
	send := func(sig os.Signal) func(*testing.T, *trial) {
		return func(t *testing.T, r *trial) {
			r.until(t, "prêt")
			pid, err := strconv.Atoi(r.values["node"])
			if err != nil {
				t.Fatal(err)
			}
			p, err := os.FindProcess(pid)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.Signal(sig); err != nil {
				t.Fatal(err)
			}
		}
	}
	ready := func(t *testing.T, r *trial) { r.until(t, "prêt") }
	for _, c := range []struct {
		name    string
		mode    string
		timeout time.Duration
		during  func(*testing.T, *trial)
		code    int
	}{
		{name: "fin normale", mode: "0", during: ready, code: 0},
		{name: "contrôle en échec", mode: "1", during: ready, code: 1},
		{name: "essai impossible", mode: "77", during: ready, code: 77},
		{name: "délai dépassé", mode: "wait", timeout: 15 * time.Second, during: ready, code: 1},
		{name: "node tué par SIGKILL", mode: "wait", during: send(os.Kill), code: 1},
		{name: "node tué par SIGTERM", mode: "wait", during: send(syscall.SIGTERM), code: 1},
		{name: "node tué au lancement de Chrome", mode: "wait", during: func(t *testing.T, r *trial) {
			r.until(t, "node")
			pid, _ := strconv.Atoi(r.values["node"])
			syscall.Kill(pid, syscall.SIGKILL)
		}, code: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tmp := shortTmp(t)
			if c.timeout == 0 {
				c.timeout = time.Minute
			}
			ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
			defer cancel()
			r := startTrial(t, browserCommand(t, ctx, node, "testdata/chromeguard.mjs", chrome, c.mode), tmp)
			c.during(t, r)
			code := r.wait()
			if code != c.code {
				t.Errorf("code %d, attendu %d :\n%s", code, c.code, r.output.String())
			}
			checkNothingLeft(t, tmp, r.values["node"])
		})
	}
}

// victimEnv gives TestChromeGuardVictim the temporary directory of the outer test.
const victimEnv = "NEWTON_CHROME_VICTIM"

// Not a test by itself: the test process that TestChromeGuardOutlivesTest interrupts.
func TestChromeGuardVictim(t *testing.T) {
	t.Parallel()
	tmp := os.Getenv(victimEnv)
	if tmp == "" {
		t.Skip("lancé seulement par TestChromeGuardOutlivesTest")
	}
	node, chrome := guardTools(t)
	r := startTrial(t, browserCommand(t, context.Background(), node, "testdata/chromeguard.mjs", chrome, "wait"), tmp)
	for _, key := range []string{"node", "prêt"} {
		fmt.Println(key, r.until(t, key))
	}
	r.wait()
}

// The test process dies while its browser runs: nothing remains, though the script would never end.
func TestChromeGuardOutlivesTest(t *testing.T) {
	t.Parallel()
	guardTools(t)
	for _, c := range []struct {
		name    string
		timeout string
		stop    func(pid int) error
	}{
		// Ctrl-C signals the whole foreground group.
		{name: "SIGINT au groupe", stop: func(pid int) error { return syscall.Kill(-pid, syscall.SIGINT) }},
		{name: "SIGTERM au processus de test", stop: func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }},
		{name: "délai de go test dépassé", timeout: "15s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tmp := shortTmp(t)
			if c.timeout == "" {
				c.timeout = "1m"
			}
			victim := exec.Command(os.Args[0], "-test.run=^TestChromeGuardVictim$", "-test.timeout="+c.timeout)
			victim.Env = append(os.Environ(), unsupervised(t), victimEnv+"="+tmp)
			victim.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			// The victim keeps the outer TMPDIR: tmp is given to the command it starts only.
			r := startTrial(t, victim, os.TempDir())
			r.until(t, "prêt")
			if c.stop != nil {
				if err := c.stop(victim.Process.Pid); err != nil {
					t.Fatal(err)
				}
			}
			if code := r.wait(); code == 0 {
				t.Errorf("le processus de test n'a pas été interrompu :\n%s", r.output.String())
			}
			checkNothingLeft(t, tmp, r.values["node"])
		})
	}
}

// Killing the node of one guard touches neither the processes nor the files of another browser.
func TestChromeGuardLeavesOthersAlone(t *testing.T) {
	t.Parallel()
	node, chrome := guardTools(t)
	tmp := shortTmp(t)
	goFile := filepath.Join(t.TempDir(), "go")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	start := func(args ...string) *trial {
		args = append([]string{"testdata/chromeguard.mjs", chrome}, args...)
		r := startTrial(t, browserCommand(t, ctx, node, args...), tmp)
		r.until(t, "prêt")
		return r
	}
	killed, other := start("wait"), start("0", goFile)

	pid, err := strconv.Atoi(killed.values["node"])
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if code := killed.wait(); code != 1 {
		t.Errorf("code %d, attendu 1 :\n%s", code, killed.output.String())
	}
	profile := other.values["profil"]
	if _, err := os.Stat(filepath.Join(profile, "DevToolsActivePort")); err != nil {
		t.Error("profil de l'autre navigateur touché :", err)
	}
	if line, err := os.ReadFile("/proc/" + other.values["chrome"] + "/cmdline"); err != nil || !bytes.Contains(line, []byte(profile)) {
		t.Error("Chrome de l'autre navigateur arrêté :", err)
	}
	if n := processesCiting(filepath.Dir(killed.values["profil"])); n != 0 {
		t.Error("processus restants du navigateur interrompu :", n)
	}

	if err := os.WriteFile(goFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := other.wait(); code != 0 {
		t.Errorf("code %d, attendu 0 :\n%s", code, other.output.String())
	}
	checkNothingLeft(t, tmp, other.values["node"])
}
