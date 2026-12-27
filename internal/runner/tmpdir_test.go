package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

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
		if err := os.RemoveAll(dir); err != nil {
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
