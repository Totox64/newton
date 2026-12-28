package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"newton/internal/measure"
)

// The shell of the agent's Bash tool has a standard input that nobody closes. A prefixed command that reads it must
// get end of file at once, and the inputs the command provides itself must stay whole.
func TestPrefixedCommandGetsEmptyStdin(t *testing.T) {
	t.Parallel()
	bin := buildNewton(t)
	_, sock := recorder(t)
	absent := filepath.Join(shortDir(t), "absent.sock")
	cases := []struct {
		name, command  string
		sock           string
		stdout, stderr string
		code           int
	}{
		{name: "grep without file", command: `f=; grep motif $f`, code: 1},
		{name: "leading cat", command: `cat > /dev/null; echo suite`, stdout: "suite\n"},
		{name: "read on second line", command: "echo a\ncat\necho $LINENO", stdout: "a\n3\n"},
		{name: "heredoc", command: "cat <<'EOF'\none\ntwo\nEOF", stdout: "one\ntwo\n"},
		{name: "pipe", command: `printf 'one\ntwo\n' | cat`, stdout: "one\ntwo\n"},
		{name: "file redirection", command: "printf 'from file\\n' > f; cat < f", stdout: "from file\n"},
		{name: "Newton unreachable", command: `f=; grep motif $f`, sock: absent, code: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := sock
			if c.sock != "" {
				s = c.sock
			}
			got := bashOpenStdin(t, measure.Prefix(bin, s, "tok")+c.command)
			want := outcome{stdout: c.stdout, stderr: c.stderr, code: c.code}
			if got != want {
				t.Fatalf("want %+v\ngot %+v", want, got)
			}
		})
	}
}

// bashOpenStdin runs a script with a standard input left open and empty until the script ends. It fails the test
// instead of blocking when the script waits for this input.
func bashOpenStdin(t *testing.T, script string) outcome {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "bash", "-c", script)
	c.Dir = t.TempDir()
	c.Stdin = r
	var o, e bytes.Buffer
	c.Stdout, c.Stderr = &o, &e
	// The whole group is killed: a blocked child of bash would otherwise survive and keep the outputs open.
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
	err = c.Run()
	if ctx.Err() != nil {
		t.Fatal("the command is still waiting for its standard input after 20 s")
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return outcome{stdout: o.String(), stderr: e.String(), code: c.ProcessState.ExitCode()}
}
