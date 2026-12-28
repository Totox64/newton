package main

// The tests of this package run under a root of their own, which leaves nothing behind even when they are
// interrupted. The test binary started by « go test » is the supervisor: it creates the root in the temporary
// directory, locks it, runs itself again with TMPDIR set to the root, waits, then stops the processes left and
// removes the root. What a killed supervisor left is removed by the next run.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// rootEnv marks the child of the supervisor and gives it its root.
const rootEnv = "NEWTON_TESTS_ROOT"

// rootPrefix is short on purpose: Unix sockets are created below the root, and their path is limited to 107
// characters.
const rootPrefix = "nct-"

var rootName = regexp.MustCompile(`^nct-[0-9]+$`)

// oldName is the directory of the runs which had no root: it has no lock.
var oldName = regexp.MustCompile(`^claude-interdit-[0-9]+$`)

// lockDir locks dir without waiting. The lock is held until the file is closed; the processes started do not
// inherit it.
func lockDir(dir string) (*os.File, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// newRoot creates and locks the root of this run. Another run can remove it before it is locked: the path must
// still designate the locked directory, else another root is created.
func newRoot() (string, *os.File, error) {
	var last error
	for range 10 {
		root, err := os.MkdirTemp("", rootPrefix)
		if err != nil {
			return "", nil, err
		}
		lock, err := lockDir(root)
		if err != nil {
			last = err
			continue
		}
		held, err1 := lock.Stat()
		named, err2 := os.Lstat(root)
		if err1 == nil && err2 == nil && os.SameFile(held, named) {
			return root, lock, nil
		}
		lock.Close()
		last = errors.Join(err1, err2)
	}
	return "", nil, fmt.Errorf("aucune racine de test n'a pu être verrouillée : %w", last)
}

// unsupervised is the environment entry which makes a test binary started by a test run its tests directly, in the
// temporary directory it is given: the tests of the browser guard look at what is left there, which a supervisor
// would remove.
func unsupervised(t *testing.T) string {
	t.Helper()
	return rootEnv + "=" + t.TempDir()
}

// prepareRoot fills the root and returns the environment of the child.
func prepareRoot(root string) ([]string, error) {
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		return nil, err
	}
	// The real Newton executable, started without --test, updates the « claude » it finds: the tests which start it
	// (launcher included) must never reach the one of the machine.
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		return nil, err
	}
	env := append(os.Environ(), rootEnv+"="+root, "TMPDIR="+root,
		"GOTMPDIR=", // t.TempDir() prefers it to TMPDIR
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		x := filepath.Join(root, "x")
		if err := os.Mkdir(x, 0o700); err != nil {
			return nil, err
		}
		env = append(env, "XDG_RUNTIME_DIR="+x)
	}
	return env, nil
}

// leftovers returns the directories of tmp whose name matches, links and directories of other users excepted.
func leftovers(tmp string, name *regexp.Regexp) (dirs []string) {
	all, _ := os.ReadDir(tmp)
	for _, e := range all {
		if !name.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(tmp, e.Name())
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) == os.Getuid() {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// sweepRoots removes the roots of tmp whose supervisor is gone: nothing holds their lock.
func sweepRoots(tmp string) {
	for _, root := range leftovers(tmp, rootName) {
		if lock, err := lockDir(root); err == nil {
			removeRoot(root)
			lock.Close()
		}
	}
}

// sweepOldDirs removes the claude-interdit-* of tmp which no run uses. No process is stopped for them: in case of
// doubt, the directory stays until a later run.
func sweepOldDirs(tmp string) {
	for _, dir := range leftovers(tmp, oldName) {
		fi, err := os.Lstat(dir)
		if err != nil || oldDirUsed(dir, fi.ModTime(), processes()) {
			continue
		}
		if err := removeAll(dir); err != nil {
			fmt.Fprintln(os.Stderr, "ancien dossier de test non supprimé :", dir, err)
		}
	}
}

// oldDirUsed says whether one of pids may use dir: it has it in its PATH, or it is a test binary of cmd/newton
// started before the last change of dir. An old test process does not show in /proc the PATH it changed itself.
func oldDirUsed(dir string, mtime time.Time, pids []int) bool {
	for _, pid := range pids {
		if inPath(pid, dir) {
			return true
		}
		proc := fmt.Sprintf("/proc/%d/", pid)
		exe, err1 := os.Readlink(proc + "exe")
		cwd, err2 := os.Readlink(proc + "cwd")
		// The kernel adds « (deleted) » once go test has removed its build directory.
		if err1 != nil || err2 != nil || !strings.HasSuffix(strings.TrimSuffix(exe, " (deleted)"), ".test") ||
			!strings.HasSuffix(strings.TrimSuffix(cwd, " (deleted)"), "/cmd/newton") {
			continue
		}
		if start, ok := startTime(pid); !ok || start.Before(mtime.Add(2*time.Second)) {
			return true
		}
	}
	return false
}

// startTime is when pid started: its 22nd field of /proc/<pid>/stat, in hundredths of a second since the boot.
func startTime(pid int) (time.Time, bool) {
	stat, err1 := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	system, err2 := os.ReadFile("/proc/stat")
	if err1 != nil || err2 != nil {
		return time.Time{}, false
	}
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	_, after, found := strings.Cut(string(system), "\nbtime ")
	if len(fields) < 20 || !found {
		return time.Time{}, false
	}
	line, _, _ := strings.Cut(after, "\n")
	boot, err1 := strconv.ParseInt(line, 10, 64)
	ticks, err2 := strconv.ParseInt(fields[19], 10, 64)
	if err1 != nil || err2 != nil {
		return time.Time{}, false
	}
	return time.Unix(boot, 0).Add(time.Duration(ticks) * 10 * time.Millisecond), true
}

// supervise runs the tests in a child process under a new root and returns the exit code.
func supervise() int {
	// Caught before the root exists: an interrupt never leaves it behind.
	signals := make(chan os.Signal, 8)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	sweepRoots(os.TempDir())
	sweepOldDirs(os.TempDir())
	root, lock, err := newRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer lock.Close()
	defer removeRoot(root)
	env, err := prepareRoot(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.Env = os.Stdin, os.Stdout, os.Stderr, env
	// The child does not outlive a killed supervisor. Pdeathsig follows the thread which starts the child.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	done := make(chan struct{})
	go func() {
		cmd.Wait()
		close(done)
	}()
	var interrupted syscall.Signal
	received := func(s os.Signal) {
		if s == syscall.SIGQUIT {
			cmd.Process.Signal(s) // the child prints its stacks
			return
		}
		interrupted = s.(syscall.Signal)
		cmd.Process.Kill() // nothing must create files or processes during the removal
	}
	for running := true; running; {
		select {
		case s := <-signals:
			received(s)
		case <-done:
			running = false
		}
	}
	// Ctrl-C reaches the child too, which can end before the signal is read here.
	for len(signals) > 0 {
		received(<-signals)
	}
	if interrupted != 0 {
		return 128 + int(interrupted)
	}
	return exitCode(cmd.ProcessState)
}

// exitCode is the code of the child, or 128 plus the signal which killed it.
func exitCode(state *os.ProcessState) int {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return state.ExitCode()
}

// removeRoot stops the processes of the root and removes it. A process being stopped can recreate files: it takes
// two passes in a row which find nothing, within 5 seconds. A failure is reported and does not change the exit code.
func removeRoot(root string) {
	waitGuards(root, 10*time.Second)
	var err error
	clean := 0
	for deadline := time.Now().Add(5 * time.Second); clean < 2 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		found := killRootProcesses(root)
		if _, statErr := os.Lstat(root); !os.IsNotExist(statErr) {
			found = true
			err = removeAll(root)
		}
		removeShortcuts(root)
		if found {
			clean = 0
		} else {
			clean++
		}
	}
	switch {
	case clean >= 2:
	case err != nil:
		fmt.Fprintln(os.Stderr, "racine de test incomplètement supprimée :", root, err)
	default:
		fmt.Fprintln(os.Stderr, "racine de test : des processus ou des dossiers revenaient encore après 5 s :", root)
	}
}

// waitGuards waits for the browser guards of the root, which end by themselves once their test is dead. A guard finds
// all the processes of its command, even those which nothing else attaches to the root: killed first, it would leave
// them behind.
func waitGuards(root string, limit time.Duration) {
	bin := filepath.Join(root, "bin")
	guarding := func(pid int) bool {
		return inPath(pid, bin) && slices.Contains(procStrings(pid, "environ"), guardEnv+"=1")
	}
	for deadline := time.Now().Add(limit); time.Now().Before(deadline) && slices.ContainsFunc(processes(), guarding); {
		time.Sleep(20 * time.Millisecond)
	}
}

// removeAll removes dir, even if an interrupted test left a directory without write permission.
func removeAll(dir string) error {
	if os.RemoveAll(dir) == nil {
		return nil
	}
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, _ error) error {
		if d != nil && d.IsDir() {
			os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// processes returns the pids of the other processes of the machine.
func processes() (pids []int) {
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, dir := range dirs {
		if pid, err := strconv.Atoi(filepath.Base(dir)); err == nil && pid != os.Getpid() {
			pids = append(pids, pid)
		}
	}
	return pids
}

// procStrings reads a file of /proc made of strings ended by a zero byte. Nothing is read from a process of
// another user.
func procStrings(pid int, file string) []string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/%s", pid, file))
	if err != nil {
		return nil
	}
	var out []string
	for _, s := range bytes.Split(b, []byte{0}) {
		out = append(out, string(s))
	}
	return out
}

// inPath says whether the PATH of pid contains dir followed by another entry.
func inPath(pid int, dir string) bool {
	for _, kv := range procStrings(pid, "environ") {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			return strings.Contains(path, dir+string(os.PathListSeparator))
		}
	}
	return false
}

// killRootProcesses kills the processes of the root and says whether there was one. They are recognised by their
// PATH, or, for Chrome which erases its environment, by its profile. Chrome also rewrites its command line as a single
// string: the profile is looked for inside the arguments too. Other variables are not looked at: PWD would designate
// the shell of a user.
func killRootProcesses(root string) (found bool) {
	bin := filepath.Join(root, "bin")
	profile := "--user-data-dir=" + root + "/"
	for _, pid := range processes() {
		mine := inPath(pid, bin)
		for _, arg := range procStrings(pid, "cmdline") {
			mine = mine || strings.HasPrefix(arg, profile) || strings.Contains(arg, " "+profile)
		}
		if mine && syscall.Kill(pid, syscall.SIGKILL) == nil {
			found = true
		}
	}
	return found
}

// removeShortcuts removes the /tmp/newton-nav-* of « newton navigateur » which point into the root: their path is
// fixed, outside the temporary directory.
func removeShortcuts(root string) {
	links, _ := filepath.Glob("/tmp/newton-nav-*/t")
	for _, link := range links {
		if target, err := os.Readlink(link); err == nil && strings.HasPrefix(target, root+"/") && os.Remove(link) == nil {
			os.Remove(filepath.Dir(link))
		}
	}
}
