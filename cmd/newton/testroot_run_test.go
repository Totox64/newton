package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"newton/internal/update"
)

// The tests of this file run the test binary again, with a temporary directory of their own, on a « victim » test.
const (
	rootVictimEnv   = "NEWTON_TESTS_VICTIM"        // what the victim does
	victimReportEnv = "NEWTON_TESTS_VICTIM_REPORT" // where the victim writes, outside its temporary directory
	// sleeperEnv makes the test binary only wait. It stands for any program, under any name: /bin/sleep cannot,
	// when it is a single executable which picks its command from the name it is started with.
	sleeperEnv = "NEWTON_TESTS_SLEEPER"
)

func victimMode(t *testing.T) string {
	t.Helper()
	mode := os.Getenv(rootVictimEnv)
	if mode == "" {
		t.Skip("test victime : lancé seulement par les tests de la racine temporaire")
	}
	return mode
}

type victim struct {
	cmd    *exec.Cmd
	tmp    string // its TMPDIR
	report string
	out    *syncBuffer
	done   chan struct{}
}

// startVictim runs the test binary on the tests matching run, with tmp as temporary directory.
func startVictim(t *testing.T, tmp, mode, run string, args ...string) *victim {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	v := &victim{tmp: tmp, report: t.TempDir(), out: &syncBuffer{}, done: make(chan struct{})}
	v.cmd = exec.Command(exe, append([]string{"-test.run=" + run, "-test.v", "-test.parallel=2"}, args...)...)
	v.cmd.Stdout, v.cmd.Stderr = v.out, v.out
	v.cmd.WaitDelay = 2 * time.Second
	for _, kv := range os.Environ() {
		// Without XDG_RUNTIME_DIR, the sockets of the victim stay in its own root.
		if !strings.HasPrefix(kv, "XDG_RUNTIME_DIR=") && !strings.HasPrefix(kv, "TMPDIR=") {
			v.cmd.Env = append(v.cmd.Env, kv)
		}
	}
	v.cmd.Env = append(v.cmd.Env, "TMPDIR="+tmp, rootVictimEnv+"="+mode, victimReportEnv+"="+v.report)
	if err := v.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		v.cmd.Wait()
		close(v.done)
	}()
	t.Cleanup(func() {
		v.cmd.Process.Kill()
		<-v.done
	})
	return v
}

// exit waits for the end of the victim and returns its exit code.
func (v *victim) exit(t *testing.T, limit time.Duration) int {
	t.Helper()
	select {
	case <-v.done:
		return v.cmd.ProcessState.ExitCode()
	case <-time.After(limit):
		t.Fatalf("la victime ne s'arrête pas :\n%s", v.out.String())
		return 0
	}
}

func entries(t *testing.T, dir string) (names []string) {
	t.Helper()
	all, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		names = append(names, e.Name())
	}
	return names
}

// TestRootVictim checks what a test sees of its root, then passes or fails.
func TestRootVictim(t *testing.T) {
	t.Parallel()
	mode := victimMode(t)
	root := os.TempDir()
	if !rootName.MatchString(filepath.Base(root)) {
		t.Fatal("TMPDIR n'est pas une racine :", root)
	}
	if claude, err := exec.LookPath("claude"); err != nil || claude != filepath.Join(root, "bin", "claude") {
		t.Fatal("« claude » atteint :", claude, err)
	}
	if binDir != filepath.Join(root, "bin") || os.Getenv(rootEnv) != "" || os.Getenv("GOTMPDIR") != "" {
		t.Fatal(binDir, os.Getenv(rootEnv), os.Getenv("GOTMPDIR"))
	}
	if x := os.Getenv("XDG_RUNTIME_DIR"); x != filepath.Join(root, "x") {
		t.Fatal("XDG_RUNTIME_DIR :", x)
	}
	if dir := t.TempDir(); !strings.HasPrefix(dir, root+"/") {
		t.Fatal("t.TempDir() hors de la racine :", dir)
	}
	if mode == "fail" {
		t.Fatal("échec voulu")
	}
}

// A run which reaches its end leaves nothing and returns the exit code of its tests.
func TestRootRemovedAfterRun(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]int{"pass": 0, "fail": 1} {
		tmp := shortDir(t)
		v := startVictim(t, tmp, mode, "^TestRootVictim$")
		if code := v.exit(t, time.Minute); code != want || !strings.Contains(v.out.String(), "TestRootVictim") {
			t.Fatalf("%s : code %d\n%s", mode, code, v.out.String())
		}
		if left := entries(t, tmp); len(left) != 0 {
			t.Fatal(mode, "restes :", left)
		}
	}
}

// report writes a value of the victim for the test which runs it; the file appears complete.
func report(t *testing.T, name, value string) {
	t.Helper()
	path := filepath.Join(os.Getenv(victimReportEnv), name)
	if err := os.WriteFile(path+".tmp", []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
}

// reported waits for a value written by the victim.
func (v *victim) reported(t *testing.T, name string) (value string) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(filepath.Join(v.report, name)); err == nil {
			return string(b)
		}
		select {
		case <-v.done:
			t.Fatalf("la victime s'est arrêtée avant d'écrire %s :\n%s", name, v.out.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s jamais écrit :\n%s", name, v.out.String())
		}
	}
}

// TestRootVictimLauncher starts a real launcher with its Newton, then waits to be interrupted.
func TestRootVictimLauncher(t *testing.T) {
	t.Parallel()
	victimMode(t)
	data := installed(t)
	l := startLauncher(t, update.DirOf(data).Link(), data, freeAddr(t),
		"NEWTON_CLAUDE_BIN="+buildFake(t), "NEWTON_DOCKER_SOCK="+filepath.Join(t.TempDir(), "absent.sock"))
	newton := children(l.cmd.Process.Pid)
	if len(newton) != 1 {
		t.Fatal(newton)
	}
	report(t, "launcher", strconv.Itoa(l.cmd.Process.Pid))
	report(t, "newton", strconv.Itoa(newton[0]))
	time.Sleep(time.Hour)
}

// TestRootVictimStubborn starts a detached process which ignores SIGTERM and keeps creating files, and one which
// looks like Chrome in /proc, then waits to be interrupted.
func TestRootVictimStubborn(t *testing.T) {
	t.Parallel()
	victimMode(t)
	dir := filepath.Join(t.TempDir(), "revient")
	c := exec.Command("sh", "-c", `trap "" TERM INT HUP; while :; do mkdir -p "$0"; : > "$0/f"; sleep 0.02; done`, dir)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "fichier créé", func() bool { _, err := os.Stat(filepath.Join(dir, "f")); return err == nil })
	report(t, "stubborn", strconv.Itoa(c.Process.Pid))
	// Chrome erases its environment and rewrites its command line as a single string: only the profile, in the
	// middle of it, attaches it to the root.
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	chrome := exec.Command(exe)
	chrome.Args[0] = "/opt/google/chrome/chrome --headless=new --user-data-dir=" + t.TempDir() + "/profil about:blank"
	chrome.Env = []string{sleeperEnv + "=1"} // no PATH
	chrome.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := chrome.Start(); err != nil {
		t.Fatal(err)
	}
	report(t, "chrome", strconv.Itoa(chrome.Process.Pid))
	time.Sleep(time.Hour)
}

// running says whether pid is a process which has not ended.
func running(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return err == nil && !strings.Contains(string(b), ") Z ")
}

// hanging starts a victim with its two waiting tests and returns the processes they started.
func hanging(t *testing.T, tmp string, args ...string) (*victim, map[string]int) {
	t.Helper()
	v := startVictim(t, tmp, "hang", "^TestRootVictim(Launcher|Stubborn)$", args...)
	pids := map[string]int{}
	for _, name := range []string{"launcher", "newton", "stubborn", "chrome"} {
		pid, err := strconv.Atoi(v.reported(t, name))
		if err != nil {
			t.Fatal(err)
		}
		pids[name] = pid
		t.Cleanup(func() {
			if running(pid) {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		})
	}
	// A process which ended by itself would make « it no longer runs » true without any cleanup.
	for name, pid := range pids {
		if !running(pid) {
			t.Fatal(name, "ne tourne déjà plus avant la coupure")
		}
	}
	return v, pids
}

// shortcut creates, as « newton navigateur » does, a link in /tmp to a directory.
func shortcut(t *testing.T, target string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "newton-nav-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	link := filepath.Join(dir, "t")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return dir
}

func rootOf(t *testing.T, tmp string) string {
	t.Helper()
	roots, _ := filepath.Glob(filepath.Join(tmp, rootPrefix+"*"))
	if len(roots) != 1 {
		t.Fatal("racines :", roots)
	}
	return roots[0]
}

// An interrupted run leaves no directory and no process, even those of a launcher or of a detached process.
func TestRootRemovedAfterInterrupt(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			tmp, elsewhere := shortDir(t), shortDir(t)
			v, pids := hanging(t, tmp)
			// The shortcuts point to existing directories: « newton navigateur » removes the dangling ones itself.
			inside := shortcut(t, filepath.Join(rootOf(t, tmp), "bin"))
			outside := shortcut(t, elsewhere)
			if err := v.cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if code := v.exit(t, 10*time.Second); code != 128+int(sig) {
				t.Fatalf("code %d\n%s", code, v.out.String())
			}
			check := func(when string) {
				if left := entries(t, tmp); len(left) != 0 {
					t.Error(when, "restes :", left)
				}
				for name, pid := range pids {
					if running(pid) {
						t.Error(when, name, "tourne encore")
					}
				}
			}
			check("à la fin :")
			if _, err := os.Lstat(inside); !os.IsNotExist(err) {
				t.Error("le raccourci vers la racine reste")
			}
			if _, err := os.Lstat(outside); err != nil {
				t.Error("un raccourci étranger a été supprimé")
			}
			time.Sleep(10 * time.Second)
			check("10 s plus tard :")
		})
	}
}

// killed kills the supervisor of v, which cannot clean anything.
func (v *victim) killed(t *testing.T) {
	t.Helper()
	if err := v.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	v.exit(t, 10*time.Second)
}

// nextRun runs another, short, test binary with the same temporary directory.
func nextRun(t *testing.T, tmp string) {
	t.Helper()
	v := startVictim(t, tmp, "pass", "^TestRootVictim$")
	if code := v.exit(t, time.Minute); code != 0 {
		t.Fatalf("code %d\n%s", code, v.out.String())
	}
}

// The next run removes what a killed run left, and stops its processes.
func TestRootSweptByNextRun(t *testing.T) {
	t.Parallel()
	tmp := shortDir(t)
	v, pids := hanging(t, tmp)
	root := rootOf(t, tmp)
	v.killed(t)
	if _, err := os.Stat(root); err != nil || !running(pids["stubborn"]) {
		t.Fatal("la coupure n'a rien laissé à rattraper", err)
	}
	nextRun(t, tmp)
	if left := entries(t, tmp); len(left) != 0 {
		t.Error("restes :", left)
	}
	for name, pid := range pids {
		if running(pid) {
			t.Error(name, "tourne encore")
		}
	}
}

// -test.timeout ends the tests by a panic: nothing is left once the next run is over.
func TestRootRemovedAfterTestTimeout(t *testing.T) {
	t.Parallel()
	tmp := shortDir(t)
	// Long enough for the launcher to start on a loaded machine.
	v, pids := hanging(t, tmp, "-test.timeout=20s")
	if code := v.exit(t, time.Minute); code != 2 {
		t.Fatalf("code %d\n%s", code, v.out.String())
	}
	nextRun(t, tmp)
	if left := entries(t, tmp); len(left) != 0 {
		t.Error("restes :", left)
	}
	for name, pid := range pids {
		if running(pid) {
			t.Error(name, "tourne encore")
		}
	}
}

// A run does not touch what another one uses, however old, nor what does not come from these tests.
func TestRootSweepLeavesOthers(t *testing.T) {
	t.Parallel()
	tmp, elsewhere := shortDir(t), shortDir(t)
	v := startVictim(t, tmp, "wait", "^TestRootVictimWaits$")
	v.reported(t, "ready")
	root := rootOf(t, tmp)
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(root, old, old); err != nil {
		t.Fatal(err)
	}
	foreign := []string{"nct-notes", "nct-12", "nct-34", "nct-56x", "claude-interdit-notes", "claude-interdit-12", "autre"}
	if err := errors.Join(
		os.Mkdir(filepath.Join(tmp, "nct-notes"), 0o700),
		os.WriteFile(filepath.Join(tmp, "nct-12"), nil, 0o600), // a file
		os.Symlink(elsewhere, filepath.Join(tmp, "nct-34")),    // a link
		os.Mkdir(filepath.Join(tmp, "nct-56x"), 0o700),
		os.Mkdir(filepath.Join(tmp, "claude-interdit-notes"), 0o700),
		os.WriteFile(filepath.Join(tmp, "claude-interdit-12"), nil, 0o600),
		os.Mkdir(filepath.Join(tmp, "autre"), 0o700),
		os.WriteFile(filepath.Join(elsewhere, "garde"), nil, 0o600),
	); err != nil {
		t.Fatal(err)
	}
	nextRun(t, tmp)
	if _, err := os.Stat(filepath.Join(root, "bin", "claude")); err != nil {
		t.Error("la racine de l'exécution en cours a été touchée :", err)
	}
	if err := os.WriteFile(filepath.Join(v.report, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := v.exit(t, time.Minute); code != 0 {
		t.Fatalf("code %d\n%s", code, v.out.String())
	}
	left := entries(t, tmp)
	slices.Sort(left)
	slices.Sort(foreign)
	if !slices.Equal(left, foreign) {
		t.Error("éléments étrangers :", left)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "garde")); err != nil {
		t.Error("la cible du lien a été touchée :", err)
	}
}

// TestRootVictimWaits keeps a run going until it is told to end, then checks that its files are still there.
func TestRootVictimWaits(t *testing.T) {
	t.Parallel()
	victimMode(t)
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	report(t, "ready", "")
	waitUntil(t, "fin demandée", func() bool {
		_, err := os.Stat(filepath.Join(os.Getenv(victimReportEnv), "go"))
		return err == nil
	})
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath(filepath.Join(os.TempDir(), "bin", "claude")); err != nil {
		t.Fatal(err)
	}
}

// oldDir creates a directory as the runs before the roots left them, last modified at mtime.
func oldDir(t *testing.T, tmp, name string, mtime time.Time) string {
	t.Helper()
	dir := filepath.Join(tmp, name)
	if err := errors.Join(
		os.Mkdir(dir, 0o700),
		os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o755),
		os.Chtimes(dir, mtime, mtime),
	); err != nil {
		t.Fatal(err)
	}
	return dir
}

// sleeper starts exe, a copy of the test binary, so that it only waits, and stops it at the end of the test. It returns once /proc shows the new
// program: just after Start, exe can still be the one of the parent, and environ can still be empty.
func sleeper(t *testing.T, exe, cwd string, env ...string) int {
	t.Helper()
	c := exec.Command(exe)
	c.Dir, c.Env = cwd, append(append(os.Environ(), sleeperEnv+"=1"), env...)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Process.Kill()
		c.Wait()
	})
	want, err := os.Stat(exe)
	if err != nil {
		t.Fatal(err)
	}
	proc := "/proc/" + strconv.Itoa(c.Process.Pid) + "/exe"
	waitUntil(t, "programme lancé", func() bool {
		got, err := os.Stat(proc)
		return err == nil && os.SameFile(got, want) && len(procStrings(c.Process.Pid, "environ")) > 1
	})
	return c.Process.Pid
}

// The directories left before the roots are removed, unless a run may still use them.
func TestRootSweepsOldDirs(t *testing.T) {
	t.Parallel()
	tmp := shortDir(t)
	old := time.Now().Add(-48 * time.Hour)
	oldDir(t, tmp, "claude-interdit-1", old)
	inUse := oldDir(t, tmp, "claude-interdit-2", old)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Outside cmd/newton: only its PATH makes it hold a directory.
	sleeper(t, exe, t.TempDir(), "PATH="+inUse+string(os.PathListSeparator)+os.Getenv("PATH"))
	nextRun(t, tmp)
	if left := entries(t, tmp); !slices.Equal(left, []string{"claude-interdit-2"}) {
		t.Fatal("restes :", left)
	}
}

// An old test process does not show in /proc the PATH it changed: a test binary of cmd/newton started before the
// last change of a directory keeps it.
func TestRootOldDirHeldByOldTestBinary(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	pkg, other := filepath.Join(base, "cmd", "newton"), filepath.Join(base, "cmd", "autre")
	if err := errors.Join(os.MkdirAll(pkg, 0o700), os.MkdirAll(other, 0o700)); err != nil {
		t.Fatal(err)
	}
	testBin, plain := filepath.Join(base, "newton.test"), filepath.Join(base, "newton")
	writeExec(t, testBin, string(program))
	writeExec(t, plain, string(program))
	held, elsewhere, notATest := sleeper(t, testBin, pkg), sleeper(t, testBin, other), sleeper(t, plain, pkg)
	dir := filepath.Join(base, "claude-interdit-3")
	now := time.Now()
	for _, c := range []struct {
		what  string
		pid   int
		mtime time.Time
		want  bool
	}{
		{"binaire de test antérieur", held, now, true},
		{"binaire de test postérieur", held, now.Add(-time.Hour), false},
		{"autre dossier courant", elsewhere, now, false},
		{"pas un binaire de test", notATest, now, false},
	} {
		if got := oldDirUsed(dir, c.mtime, []int{c.pid}); got != c.want {
			t.Error(c.what, got)
		}
	}
}

// TestRootVictimGuarded runs under the browser guard a command which leaves a detached process without environment,
// then waits to be interrupted: only the guard knows that this process comes from the tests.
func TestRootVictimGuarded(t *testing.T) {
	t.Parallel()
	victimMode(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	c := browserCommand(t, context.Background(), "sh", "-c",
		`setsid env -i sleep 60 & echo $! > "$0.tmp" && mv "$0.tmp" "$0"; wait`, pidFile)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "processus lancé", func() bool { _, err := os.Stat(pidFile); return err == nil })
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	report(t, "guarded", strings.TrimSpace(string(b)))
	time.Sleep(time.Hour)
}

// After an interrupt, the browser guards of the run end their own cleanup before anything kills them.
func TestRootLetsBrowserGuardsFinish(t *testing.T) {
	t.Parallel()
	tmp := shortDir(t)
	v := startVictim(t, tmp, "hang", "^TestRootVictimGuarded$")
	pid, err := strconv.Atoi(v.reported(t, "guarded"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if running(pid) {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	if err := v.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := v.exit(t, 10*time.Second); code != 128+int(syscall.SIGTERM) {
		t.Fatalf("code %d\n%s", code, v.out.String())
	}
	if running(pid) {
		t.Error("un processus lancé sous le gardien tourne encore")
	}
	if left := entries(t, tmp); len(left) != 0 {
		t.Error("restes :", left)
	}
}
