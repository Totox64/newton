package main

import (
	"bytes"
	"encoding/json"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/measure"
)

const hookInput = `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls","timeout":1000}}`

func runBin(t *testing.T, bin, stdin string, env []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	c := exec.Command(bin, args...)
	c.Stdin = strings.NewReader(stdin)
	c.Env = env
	var o, e bytes.Buffer
	c.Stdout, c.Stderr = &o, &e
	err := c.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, o.String(), e.String()
}

// Le sous-programme hook, avec et sans instance joignable : toujours 0, la sortie attendue.
func TestHookSubcommand(t *testing.T) {
	t.Parallel()
	bin := buildNewton(t)
	_, sock := recorder(t)
	code, out, errOut := runBin(t, bin, hookInput, []string{"NEWTON_RUN=a-1"}, "hook", sock)
	if code != 0 || errOut != "" {
		t.Fatalf("%d %q", code, errOut)
	}
	var got struct {
		H struct {
			Decision string          `json:"permissionDecision"`
			Updated  json.RawMessage `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.H.Decision != "allow" {
		t.Fatalf("%v %q", err, out)
	}
	var upd map[string]any
	json.Unmarshal(got.H.Updated, &upd)
	if cmd, _ := upd["command"].(string); !strings.HasSuffix(cmd, "; ls") || !strings.Contains(cmd, "start-cmd") || upd["timeout"] != float64(7_200_000) {
		t.Fatalf("%v", upd)
	}
	// Newton injoignable, entrée illisible, aucun argument : code 0, rien d'écrit.
	absent := filepath.Join(t.TempDir(), "absent.sock")
	for name, c := range map[string]struct {
		in   string
		args []string
	}{"injoignable": {hookInput, []string{"hook", absent}}, "illisible": {"pas du json", []string{"hook", sock}}, "sans socket": {hookInput, []string{"hook"}}} {
		code, out, errOut := runBin(t, bin, c.in, []string{"NEWTON_RUN=a-1"}, c.args...)
		if code != 0 || out != "" || errOut != "" {
			t.Errorf("%s : %d %q %q", name, code, out, errOut)
		}
	}
}

func TestStartCmdSubcommandIsSilent(t *testing.T) {
	t.Parallel()
	bin := buildNewton(t)
	for _, args := range [][]string{{"start-cmd", filepath.Join(t.TempDir(), "absent.sock"), "tok"}, {"start-cmd"}} {
		if code, out, errOut := runBin(t, bin, "", nil, args...); code != 0 || out != "" || errOut != "" {
			t.Errorf("%v : %d %q %q", args, code, out, errOut)
		}
	}
}

// noticeRecorder is a startRecorder that has a notice for every command.
type noticeRecorder struct{ startRecorder }

func (r *noticeRecorder) Bind(marker, use, token string)  {}
func (r *noticeRecorder) After(marker, use string) string { return "avis " + use }

// The after-hook subcommand: always 0 and nothing on the error output; it writes only when there is a notice.
func TestAfterHookSubcommand(t *testing.T) {
	t.Parallel()
	bin := buildNewton(t)
	sock := filepath.Join(shortDir(t), "hook.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { measure.Serve(ln, &noticeRecorder{}); close(done) }()
	t.Cleanup(func() { ln.Close(); <-done })
	const in = `{"hook_event_name":"PostToolUseFailure","tool_name":"Bash","tool_use_id":"u1"}`
	env := []string{"NEWTON_RUN=a-1"}
	code, out, errOut := runBin(t, bin, in, env, "after-hook", sock)
	want := `{"hookSpecificOutput":{"additionalContext":"avis u1","hookEventName":"PostToolUseFailure"}}`
	if code != 0 || errOut != "" || out != want {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	_, quiet := recorder(t) // a handler without notices
	absent := filepath.Join(t.TempDir(), "absent.sock")
	for name, c := range map[string]struct {
		in   string
		args []string
	}{"no notice": {in, []string{"after-hook", quiet}}, "unreachable": {in, []string{"after-hook", absent}},
		"unreadable": {"not json", []string{"after-hook", sock}}, "no socket": {in, []string{"after-hook"}}} {
		code, out, errOut := runBin(t, bin, c.in, env, c.args...)
		if code != 0 || out != "" || errOut != "" {
			t.Errorf("%s: %d %q %q", name, code, out, errOut)
		}
	}
}
