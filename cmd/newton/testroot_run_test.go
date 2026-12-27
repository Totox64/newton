package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"newton/internal/update"
)

// The tests of this file run the test binary again, with a temporary directory of their own, on a « victim » test.
const (
	victimEnv       = "NEWTON_TESTS_VICTIM"        // what the victim does
	victimReportEnv = "NEWTON_TESTS_VICTIM_REPORT" // where the victim writes, outside its temporary directory
)

func victimMode(t *testing.T) string {
	t.Helper()
	mode := os.Getenv(victimEnv)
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
	v.cmd.Env = append(v.cmd.Env, "TMPDIR="+tmp, victimEnv+"="+mode, victimReportEnv+"="+v.report)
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

// TestRootVictimStubborn starts a detached process which ignores SIGTERM and keeps creating files, then waits to be
// interrupted.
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
	for _, name := range []string{"launcher", "newton", "stubborn"} {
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
