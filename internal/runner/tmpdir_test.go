package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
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

	"newton/internal/runner"
)

// diskDir returns a directory outside /tmp: what is under /tmp is hidden from a process with a private /tmp.
func diskDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(".", "tmp-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runner.RemoveTmp(dir); err != nil {
			t.Error(err)
		}
	})
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(abs, "/tmp/") {
		t.Skip("le dépôt est sous /tmp")
	}
	return abs
}

// privateTmp returns the directory to mount on /tmp, or skips the test where the system refuses namespaces.
func privateTmp(t *testing.T) string {
	t.Helper()
	dir := diskDir(t)
	if err := runner.PrepareTmp(dir); err != nil {
		t.Fatal(err)
	}
	if err := runner.ProbeTmp(dir); err != nil {
		t.Skipf("/tmp privé impossible sur cette machine : %v", err)
	}
	return dir
}

// tmpSpec is a run of the fake CLI with a private /tmp. The fake is built outside /tmp, to stay visible.
func tmpSpec(t *testing.T, shell string) runner.Spec {
	t.Helper()
	tmp := privateTmp(t)
	bin := filepath.Join(diskDir(t), "fakeclaude")
	if out, err := exec.Command("go", "build", "-o", bin, "newton/cmd/fakeclaude").CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	script, _ := filepath.Abs("testdata/ok.jsonl")
	t.Setenv("FAKECLAUDE_SCRIPT", script)
	t.Setenv("FAKECLAUDE_SHELL", shell)
	s := spec
	s.Binary, s.WorkDir, s.TmpDir, s.Mark = bin, diskDir(t), tmp, mark(t)
	return s
}

func TestCommandPrivateTmp(t *testing.T) {
	s := spec
	s.Wrap, s.TmpDir = []string{"wrap", "--"}, "/data/tmp/t1"
	c := runner.Command(context.Background(), s, []string{"TMPDIR=/ailleurs"})
	bin := slices.Index(c.Args, "claude")
	if len(c.Args) < 3 || c.Args[0] != "wrap" || c.Args[2] != "unshare" || bin < 3 || c.Args[bin-1] != "/data/tmp/t1" {
		t.Fatalf("%q", c.Args)
	}
	// The last value of a variable wins.
	last := ""
	for _, kv := range c.Env {
		if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok {
			last = v
		}
	}
	if last != "/tmp" {
		t.Fatalf("TMPDIR=%q", last)
	}
}

// The file tools only reach the declared directories: the private /tmp is declared under the path the run sees.
func TestCommandOpensPrivateTmp(t *testing.T) {
	added := func(s runner.Spec) (dirs []string) {
		a := runner.Command(context.Background(), s, nil).Args
		for i, arg := range a[:len(a)-1] {
			if arg == "--add-dir" {
				dirs = append(dirs, a[i+1])
			}
		}
		return dirs
	}
	s := spec
	s.AddDirs = []string{"/data/pieces/7"}
	if got := added(s); !slices.Equal(got, []string{"/data/pieces/7"}) {
		t.Errorf("without a private /tmp: %q", got)
	}
	s.TmpDir = "/data/tmp/t1"
	if got := added(s); !slices.Equal(got, []string{"/data/pieces/7", "/tmp"}) {
		t.Errorf("with a private /tmp: %q", got)
	}
}

func TestRunPrivateTmp(t *testing.T) {
	name := "newton-essai-" + mark(t)
	s := tmpSpec(t, "echo x > /tmp/"+name+` && mktemp > "$FAKE_OUT/mktemp" && ssh -G localhost > "$FAKE_OUT/ssh" && echo $PPID > "$FAKE_OUT/ppid"`)
	out := diskDir(t)
	rec := filepath.Join(out, "rec.json")
	t.Setenv("FAKE_OUT", out)
	t.Setenv("FAKECLAUDE_RECORD", rec)
	if _, err := runner.Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.TmpDir, name)); err != nil {
		t.Error("le fichier écrit sous /tmp n'est pas dans le dossier de l'agent :", err)
	}
	if _, err := os.Stat("/tmp/" + name); !os.IsNotExist(err) {
		t.Error("le fichier est dans le /tmp de la machine :", err)
	}
	made, _ := os.ReadFile(filepath.Join(out, "mktemp"))
	if p := strings.TrimSpace(string(made)); !strings.HasPrefix(p, "/tmp/") {
		t.Errorf("mktemp : %q", p)
	} else if _, err := os.Stat(filepath.Join(s.TmpDir, strings.TrimPrefix(p, "/tmp/"))); err != nil {
		t.Error(err)
	}
	if ssh, _ := os.ReadFile(filepath.Join(out, "ssh")); !strings.Contains(string(ssh), "hostname localhost") {
		t.Error("ssh -G a échoué")
	}
	// The pid does not change: the process started by Newton is the CLI itself.
	var got struct{ Pid int }
	b, _ := os.ReadFile(rec)
	json.Unmarshal(b, &got)
	ppid, _ := os.ReadFile(filepath.Join(out, "ppid"))
	if got.Pid == 0 || strings.TrimSpace(string(ppid)) != strconv.Itoa(got.Pid) {
		t.Errorf("pid %d, parent du shell %q", got.Pid, ppid)
	}
}

func TestRunPrivateTmpCapabilitiesDropped(t *testing.T) {
	s := tmpSpec(t, `grep -E '^Cap(Eff|Amb|Inh)' /proc/self/status > /tmp/caps`)
	if _, err := runner.Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(s.TmpDir, "caps"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if f := strings.Fields(line); len(f) != 2 || strings.Trim(f[1], "0") != "" {
			t.Errorf("droits gardés : %s", line)
		}
	}
}

func TestRunPrivateTmpStillReportsSIGKILL(t *testing.T) {
	s := tmpSpec(t, "")
	t.Setenv("FAKECLAUDE_SELFKILL", "1")
	if _, err := runner.Run(context.Background(), s); !errors.Is(err, runner.ErrKilled) {
		t.Fatal(err)
	}
}

// detached is a command that leaves behind a process that only its /tmp links to the run: out of its group and
// without the marker. It returns once the process has written its pid, so after the marker is gone.
func detached(pidFile string) string {
	return "setsid env -u NEWTON_RUN sh -c 'echo $$ > " + pidFile + "; exec sleep 300' >/dev/null 2>&1 & " +
		"while [ ! -s " + pidFile + " ]; do sleep 0.02; done"
}

// startIn starts a process whose /tmp is dir and waits until it shows.
func startIn(t *testing.T, dir string) *exec.Cmd {
	t.Helper()
	argv := append(runner.TmpPrefix(dir), "sh", "-c", "echo ok; exec sleep 300")
	c := exec.Command(argv[0], argv[1:]...)
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Process.Kill(); c.Wait() })
	if _, err := out.Read(make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRunKillsWhatOnlyItsTmpLinksToIt(t *testing.T) {
	for _, end := range []string{"succès", "échec", "annulation"} {
		t.Run(end, func(t *testing.T) {
			out := diskDir(t)
			pidFile := filepath.Join(out, "pid")
			s := tmpSpec(t, detached(pidFile))
			other := startIn(t, privateTmp(t))
			plain := exec.Command("sleep", "300")
			if err := plain.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { plain.Process.Kill(); plain.Wait() })

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch end {
			case "échec":
				t.Setenv("FAKECLAUDE_SCRIPT", "")
				t.Setenv("FAKECLAUDE_EXIT", "3")
			case "annulation":
				t.Setenv("FAKECLAUDE_SLEEP_MS", "30000")
				go func() {
					for ctx.Err() == nil {
						if b, _ := os.ReadFile(pidFile); len(b) > 0 {
							cancel()
						}
						time.Sleep(10 * time.Millisecond)
					}
				}()
			}
			_, err := runner.Run(ctx, s)
			if (err == nil) != (end == "succès") {
				t.Fatal(err)
			}
			pid := readPid(t, pidFile)
			if !waitDead(pid) {
				syscall.Kill(pid, syscall.SIGKILL)
				t.Error("le processus détaché tourne encore")
			}
			for _, c := range []*exec.Cmd{other, plain} {
				if !alive(c.Process.Pid) {
					t.Errorf("%q arrêté alors qu'il n'est pas à l'exécution", c.Args)
				}
			}
		})
	}
}

// The /tmp of the machine is never a target: everything would be killed.
func TestKillTmpSparesTheMachine(t *testing.T) {
	c := exec.Command("sleep", "300")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Process.Kill(); c.Wait() })
	for _, dir := range []string{"/tmp", "/tmp/", "", filepath.Join(t.TempDir(), "absent")} {
		if n, _ := runner.KillTmp(dir); n != 0 {
			t.Errorf("KillTmp(%q) = %d", dir, n)
		}
	}
	if err := runner.RemoveTmp("/tmp"); err == nil {
		t.Error("RemoveTmp a accepté /tmp")
	}
	if !alive(c.Process.Pid) {
		t.Error("processus ordinaire arrêté")
	}
}

func TestRemoveTmpReadOnly(t *testing.T) {
	dir := filepath.Join(diskDir(t), "t1")
	sub := filepath.Join(dir, "mod", "cache")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(sub, "f"), []byte("x"), 0o444)
	os.Chmod(sub, 0o555)
	os.Chmod(filepath.Dir(sub), 0o555)
	if err := runner.RemoveTmp(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// commandLines returns the processes whose command line holds s.
func commandLines(s string) []string {
	var found []string
	dirs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, p := range dirs {
		if b, err := os.ReadFile(p); err == nil && bytes.Contains(b, []byte(s)) {
			found = append(found, p)
		}
	}
	return found
}

// A real Chrome overwrites its environment and leaves the process group: neither the marker nor the group finds it.
func TestRunLeavesNoChrome(t *testing.T) {
	chrome, err := exec.LookPath("google-chrome")
	if err != nil {
		t.Skip("Chrome absent")
	}
	profile := "profil-" + mark(t)
	out := filepath.Join(diskDir(t), "port")
	s := tmpSpec(t, "setsid "+chrome+" --headless=new --no-sandbox --disable-gpu --remote-debugging-port=0 --no-first-run"+
		" --user-data-dir=/tmp/"+profile+" about:blank >/dev/null 2>&1 &"+
		" i=0; while [ $i -lt 300 ] && [ ! -s /tmp/"+profile+"/DevToolsActivePort ]; do sleep 0.1; i=$((i+1)); done;"+
		" cp /tmp/"+profile+"/DevToolsActivePort "+out)
	if _, err := runner.Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal("Chrome n'a pas démarré :", err)
	}
	if left := commandLines(profile); len(left) != 0 {
		t.Errorf("Chrome tourne encore : %v", left)
	}
	if err := runner.RemoveTmp(s.TmpDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.TmpDir); !os.IsNotExist(err) {
		t.Error("le profil reste :", err)
	}
}
