package measure_test

import (
	"bytes"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/measure"
)

type fakeHandler struct {
	token    string
	markers  []string
	commands []string
	starts   chan int
}

func (f *fakeHandler) Hook(marker, command string) string {
	f.markers = append(f.markers, marker)
	f.commands = append(f.commands, command)
	return f.token
}
func (f *fakeHandler) Start(token string, pid int) {
	if f.starts != nil {
		f.starts <- pid
	}
}

func serve(t *testing.T, h measure.Handler) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "hook.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { measure.Serve(ln, h); close(done) }()
	t.Cleanup(func() { ln.Close(); <-done })
	return sock
}

func hook(t *testing.T, sock, input string, env ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := measure.Hook(strings.NewReader(input), &out, sock, env, "/opt/newton")
	return code, out.String()
}

const input = `{"session_id":"s","cwd":"/w","hook_event_name":"PreToolUse","tool_name":"Bash","tool_use_id":"t",
"tool_input":{"command":"ls -l","description":"liste","timeout":5000,"run_in_background":true,"futur":{"a":[1,2]}}}`

func TestHookRewritesOnlyCommand(t *testing.T) {
	h := &fakeHandler{token: "abc123"}
	sock := serve(t, h)
	start := time.Now()
	code, out := hook(t, sock, input, "NEWTON_RUN=inst-4", "PATH=/bin")
	if code != 0 {
		t.Fatal(code)
	}
	if time.Since(start) > time.Second {
		t.Fatal("le hook doit répondre tout de suite")
	}
	var got struct {
		H struct {
			HookEventName string
			PermDecision  string          `json:"permissionDecision"`
			Updated       json.RawMessage `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v : %q", err, out)
	}
	if got.H.HookEventName != "PreToolUse" || got.H.PermDecision != "allow" {
		t.Fatalf("%s", out)
	}
	var upd map[string]json.RawMessage
	json.Unmarshal(got.H.Updated, &upd)
	var cmd string
	json.Unmarshal(upd["command"], &cmd)
	want := measure.Prefix("/opt/newton", sock, "abc123") + "ls -l"
	if cmd != want {
		t.Fatalf("%q != %q", cmd, want)
	}
	if !strings.HasSuffix(cmd, "\nls -l") {
		t.Fatal("la commande d'origine doit rester intacte sur les lignes suivantes")
	}
	for k, v := range map[string]string{"description": `"liste"`, "timeout": `5000`, "run_in_background": `true`, "futur": `{"a":[1,2]}`} {
		if string(upd[k]) != v {
			t.Errorf("%s : %s", k, upd[k])
		}
	}
	if len(upd) != 5 {
		t.Errorf("champs : %v", upd)
	}
	if h.markers[0] != "inst-4" || h.commands[0] != "ls -l" {
		t.Fatalf("%v %v", h.markers, h.commands)
	}
}

func TestHookAbsentFieldsStayAbsent(t *testing.T) {
	sock := serve(t, &fakeHandler{token: "t"})
	_, out := hook(t, sock, `{"tool_name":"Bash","tool_input":{"command":"pwd"}}`, "NEWTON_RUN=a-1")
	var got struct {
		H struct {
			Updated map[string]json.RawMessage `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err, out)
	}
	if len(got.H.Updated) != 1 {
		t.Fatalf("%v", got.H.Updated)
	}
}

// Quelle que soit l'entrée : code 0, jamais de décision autre que « allow ».
func TestHookNeverBlocks(t *testing.T) {
	sock := serve(t, &fakeHandler{token: ""}) // exécution inconnue
	for name, in := range map[string]string{
		"vide": "", "invalide": "{pas du json", "sans tool_input": `{"tool_name":"Bash"}`,
		"sans command": `{"tool_input":{"description":"x"}}`, "command non texte": `{"tool_input":{"command":3}}`,
		"tool_input texte": `{"tool_input":"ls"}`, "marqueur inconnu": input,
	} {
		code, out := hook(t, sock, in, "NEWTON_RUN=inconnu-1")
		if code != 0 || out != "" {
			t.Errorf("%s : %d %q", name, code, out)
		}
	}
	// Pas de NEWTON_RUN : rien à mesurer.
	if code, out := hook(t, sock, input); code != 0 || out != "" {
		t.Errorf("sans marqueur : %d %q", code, out)
	}
}

func TestHookNewtonUnreachable(t *testing.T) {
	start := time.Now()
	code, out := hook(t, filepath.Join(t.TempDir(), "absent.sock"), input, "NEWTON_RUN=a-1")
	if code != 0 || out != "" || time.Since(start) > measure.ReachTimeout+time.Second {
		t.Fatalf("socket absent : %d %q %s", code, out, time.Since(start))
	}
	// Serveur qui accepte mais ne répond pas.
	sock := filepath.Join(t.TempDir(), "mute.sock")
	ln, _ := net.Listen("unix", sock)
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	start = time.Now()
	code, out = hook(t, sock, input, "NEWTON_RUN=a-1")
	if code != 0 || out != "" {
		t.Fatalf("serveur muet : %d %q", code, out)
	}
	if d := time.Since(start); d > measure.ReachTimeout+time.Second {
		t.Fatal(d)
	}
}

func TestStartCmdSendsParentPidAndIsSilent(t *testing.T) {
	h := &fakeHandler{starts: make(chan int, 1)}
	sock := serve(t, h)
	measure.StartCmd(sock, "tok")
	select {
	case pid := <-h.starts:
		if pid <= 0 {
			t.Fatal(pid)
		}
	case <-time.After(time.Second):
		t.Fatal("start non reçu")
	}
	// Injoignable : rend sans rien faire, en un temps borné.
	start := time.Now()
	measure.StartCmd(filepath.Join(t.TempDir(), "absent.sock"), "tok")
	if time.Since(start) > measure.ReachTimeout+time.Second {
		t.Fatal("trop long")
	}
}

func TestPrefixQuotes(t *testing.T) {
	p := measure.Prefix("/o'pt/newton", "/tmp/a b/hook.sock", "tok")
	if p != "'/o'\\''pt/newton' start-cmd '/tmp/a b/hook.sock' tok </dev/null >/dev/null 2>&1\n" {
		t.Fatalf("%q", p)
	}
}
