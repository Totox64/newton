package measure_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/measure"
)

type fakeHandler struct {
	token       string
	block       chan struct{} // non nil : Hook attend sa fermeture ou l'annulation de ctx
	ctxDone     chan struct{} // fermé quand le ctx de Hook est annulé
	entered     chan struct{} // fermé quand Hook est entré
	markers     []string
	commands    []string
	backgrounds []bool
	starts      chan int
}

func (f *fakeHandler) Hook(ctx context.Context, marker, command string, background bool) string {
	if f.entered != nil {
		close(f.entered)
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			if f.ctxDone != nil {
				close(f.ctxDone)
			}
			return ""
		}
	}
	f.markers = append(f.markers, marker)
	f.commands = append(f.commands, command)
	f.backgrounds = append(f.backgrounds, background)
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
	if !strings.HasSuffix(cmd, "; ls -l") {
		t.Fatal("la commande d'origine doit rester intacte, sur la même ligne")
	}
	for k, v := range map[string]string{"description": `"liste"`, "timeout": `7200000`, "run_in_background": `true`, "futur": `{"a":[1,2]}`} {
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
	if len(got.H.Updated) != 2 || string(got.H.Updated["timeout"]) != "7200000" {
		t.Fatalf("%v", got.H.Updated)
	}
}

// The timeout asked by the agent, absent, short, long or unreadable, never shortens a command: Newton stops it itself.
// The other fields are left as they are.
func TestHookRewritesTimeout(t *testing.T) {
	sock := serve(t, &fakeHandler{token: "t"})
	for name, field := range map[string]string{"absent": "", "court": `,"timeout":5000`, "maximum du CLI": `,"timeout":600000`,
		"plus long": `,"timeout":99000000`, "nul": `,"timeout":0`, "null": `,"timeout":null`, "illisible": `,"timeout":{"a":1}`} {
		_, out := hook(t, sock, `{"tool_name":"Bash","tool_input":{"command":"make","description":"d"`+field+`}}`, "NEWTON_RUN=a-1")
		upd := updatedFields(t, out)
		if string(upd["timeout"]) != "7200000" || string(upd["description"]) != `"d"` || len(upd) != 3 {
			t.Errorf("%s : %s", name, out)
		}
	}
	if measure.CLITimeout != 2*time.Hour {
		t.Errorf("CLITimeout : %s", measure.CLITimeout)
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
	if p != "'/o'\\''pt/newton' start-cmd '/tmp/a b/hook.sock' tok </dev/null >/dev/null 2>&1; exec </dev/null; " {
		t.Fatalf("%q", p)
	}
}

// Le hook attend la décision de Newton bien au-delà de la limite de 3 s de la connexion.
func TestHookWaitsLongerThanReachTimeout(t *testing.T) {
	h := &fakeHandler{token: "abc123", block: make(chan struct{}), entered: make(chan struct{})}
	sock := serve(t, h)
	go func() {
		<-h.entered
		time.Sleep(measure.ReachTimeout + time.Second)
		close(h.block)
	}()
	code, out := hook(t, sock, input, "NEWTON_RUN=inst-4")
	if code != 0 || !strings.Contains(out, `"permissionDecision":"allow"`) || !strings.Contains(out, "abc123") {
		t.Fatalf("%d %q", code, out)
	}
}

// Newton injoignable ou arrêté pendant l'attente : le hook ne rend rien et sort en 0.
func TestHookSilentWhenServerGoesAway(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "hook.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := ln.Accept()
		if err == nil {
			bufio.NewReader(c).ReadBytes('\n')
			c.Close()
		}
	}()
	code, out := hook(t, sock, input, "NEWTON_RUN=inst-4")
	ln.Close()
	if code != 0 || out != "" {
		t.Fatalf("%d %q", code, out)
	}
}

// Le client qui ferme sa connexion (hook tué) annule le contexte de la commande en attente.
func TestHookClientCloseCancelsContext(t *testing.T) {
	h := &fakeHandler{token: "x", block: make(chan struct{}), ctxDone: make(chan struct{}), entered: make(chan struct{})}
	sock := serve(t, h)
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(measure.Request{Op: "hook", Marker: "m", Command: "go test"})
	c.Write(append(b, '\n'))
	<-h.entered
	c.Close()
	select {
	case <-h.ctxDone:
	case <-time.After(5 * time.Second):
		t.Fatal("le contexte n'est pas annulé")
	}
}

type mesuresHandler struct {
	fakeHandler
	marker string
	args   []string
}

func (m *mesuresHandler) Mesures(marker string, args []string) measure.Response {
	m.marker, m.args = marker, args
	return measure.Response{Out: "sortie\n", Err: "msg", Code: 3}
}

func TestMesuresRoundTrip(t *testing.T) {
	h := &mesuresHandler{}
	sock := serve(t, h)
	resp, err := measure.CallMesures(sock, measure.Request{Marker: "a-1", Args: []string{"tokens", "--json"}}, 4*time.Second)
	if err != nil || resp.Out != "sortie\n" || resp.Err != "msg" || resp.Code != 3 {
		t.Fatalf("%+v %v", resp, err)
	}
	if h.marker != "a-1" || len(h.args) != 2 || h.args[1] != "--json" {
		t.Fatalf("%q %v", h.marker, h.args)
	}
}

// Un gestionnaire sans Mesures répond par une erreur, pas par un silence.
func TestMesuresWithoutHandlerIsAnError(t *testing.T) {
	sock := serve(t, &fakeHandler{})
	resp, err := measure.CallMesures(sock, measure.Request{Marker: "a-1"}, 4*time.Second)
	if err != nil || resp.Code == 0 || resp.Err == "" || resp.Out != "" {
		t.Fatalf("%+v %v", resp, err)
	}
}

// Un serveur qui accepte sans répondre fait échouer l'appel dans l'échéance.
func TestMesuresMuteServerTimesOut(t *testing.T) {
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
	start := time.Now()
	_, err := measure.CallMesures(sock, measure.Request{Marker: "a-1"}, 600*time.Millisecond)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("%v %s", err, time.Since(start))
	}
	if _, err := measure.CallMesures(filepath.Join(t.TempDir(), "absent.sock"), measure.Request{}, time.Second); err == nil {
		t.Fatal("socket absent")
	}
}

func updatedFields(t *testing.T, out string) map[string]json.RawMessage {
	t.Helper()
	var got struct {
		H struct {
			Updated map[string]json.RawMessage `json:"updatedInput"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v : %q", err, out)
	}
	return got.H.Updated
}

func TestHookPassesRunInBackground(t *testing.T) {
	for _, c := range []struct {
		name, field string
		want        bool
		kept        string
	}{
		{"vrai", `,"run_in_background":true`, true, "true"},
		{"faux", `,"run_in_background":false`, false, "false"},
		{"absent", ``, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := &fakeHandler{token: "t"}
			sock := serve(t, h)
			_, out := hook(t, sock, `{"tool_name":"Bash","tool_input":{"command":"pwd"`+c.field+`}}`, "NEWTON_RUN=a-1")
			if len(h.backgrounds) != 1 || h.backgrounds[0] != c.want {
				t.Fatalf("background reçu : %v", h.backgrounds)
			}
			upd := updatedFields(t, out)
			v, ok := upd["run_in_background"]
			if c.kept == "" && ok {
				t.Fatalf("le champ absent doit rester absent : %s", v)
			}
			if c.kept != "" && string(v) != c.kept {
				t.Fatalf("run_in_background : %q", v)
			}
		})
	}
}

type refusingHandler struct {
	fakeHandler
	deny string
	req  measure.Request
}

func (r *refusingHandler) Refuse(req measure.Request) string {
	r.req = req
	return r.deny
}

func TestHookDeniesRefusedCommand(t *testing.T) {
	h := &refusingHandler{fakeHandler: fakeHandler{token: "t"}, deny: "Commande non exécutée : refais-la."}
	sock := serve(t, h)
	code, out := hook(t, sock, input, "NEWTON_RUN=inst-4")
	if code != 0 {
		t.Fatal(code)
	}
	var got struct {
		H map[string]any `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v : %q", err, out)
	}
	if len(got.H) != 3 || got.H["hookEventName"] != "PreToolUse" || got.H["permissionDecision"] != "deny" ||
		got.H["permissionDecisionReason"] != h.deny {
		t.Fatalf("%s", out)
	}
	if h.req.Marker != "inst-4" || h.req.Command != "ls -l" || !h.req.Background {
		t.Fatalf("%+v", h.req)
	}
	if len(h.commands) != 0 {
		t.Fatal("une commande refusée ne doit pas demander de jeton")
	}
}

func TestHookNotRefusedIsUnchanged(t *testing.T) {
	h := &refusingHandler{fakeHandler: fakeHandler{token: "abc123"}}
	sock := serve(t, h)
	_, out := hook(t, sock, input, "NEWTON_RUN=inst-4")
	if !strings.Contains(out, `"permissionDecision":"allow"`) || !strings.Contains(out, "abc123") || len(h.commands) != 1 {
		t.Fatalf("%q %v", out, h.commands)
	}
}

// noticingHandler is a handler that keeps a notice for the commands it has bound.
type noticingHandler struct {
	fakeHandler
	notice string

	mu    sync.Mutex
	bound []string // « marker use token »
	asked []string // « marker use »
}

func (h *noticingHandler) Bind(marker, use, token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bound = append(h.bound, marker+" "+use+" "+token)
}

func (h *noticingHandler) After(marker, use string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, marker+" "+use)
	return h.notice
}

func afterHook(t *testing.T, sock, input string, env ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := measure.AfterHook(strings.NewReader(input), &out, sock, env)
	return code, out.String()
}

func TestHookBindsTheToolUseToItsToken(t *testing.T) {
	h := &noticingHandler{fakeHandler: fakeHandler{token: "abc"}}
	sock := serve(t, h)
	hook(t, sock, input, "NEWTON_RUN=inst-4")
	// Already done when the hook has its answer. Without a tool_use_id, nothing is bound.
	hook(t, sock, `{"tool_input":{"command":"ls"}}`, "NEWTON_RUN=inst-4")
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.bound) != 1 || h.bound[0] != "inst-4 t abc" {
		t.Fatalf("%q", h.bound)
	}
}

func TestHookBindsNothingWithoutAToken(t *testing.T) {
	h := &noticingHandler{}
	sock := serve(t, h)
	hook(t, sock, input, "NEWTON_RUN=inst-4")
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.bound) != 0 {
		t.Fatalf("%q", h.bound)
	}
}

func TestAfterHookGivesTheNotice(t *testing.T) {
	h := &noticingHandler{notice: "Newton : « avis » <a>"}
	sock := serve(t, h)
	for _, event := range []string{"PostToolUse", "PostToolUseFailure"} {
		code, out := afterHook(t, sock, `{"hook_event_name":"`+event+`","tool_name":"Bash","tool_use_id":"u1"}`, "NEWTON_RUN=inst-4")
		var got struct {
			H map[string]string `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 {
			t.Fatalf("%d %v %q", code, err, out)
		}
		if len(got.H) != 2 || got.H["hookEventName"] != event || got.H["additionalContext"] != h.notice {
			t.Fatalf("%q", out)
		}
	}
	if len(h.asked) != 2 || h.asked[0] != "inst-4 u1" {
		t.Fatalf("%q", h.asked)
	}
}

func TestAfterHookIsSilent(t *testing.T) {
	const after = `{"hook_event_name":"PostToolUse","tool_use_id":"u1"}`
	noNotice := serve(t, &noticingHandler{})
	noNoticer := serve(t, &fakeHandler{})
	withNotice := serve(t, &noticingHandler{notice: "avis"})
	for name, c := range map[string]struct {
		sock, in string
		env      []string
	}{
		"no notice":           {noNotice, after, []string{"NEWTON_RUN=a-1"}},
		"handler not Noticer": {noNoticer, after, []string{"NEWTON_RUN=a-1"}},
		"no tool_use_id":      {withNotice, `{"hook_event_name":"PostToolUse"}`, []string{"NEWTON_RUN=a-1"}},
		"no event name":       {withNotice, `{"tool_use_id":"u1"}`, []string{"NEWTON_RUN=a-1"}},
		"unreadable input":    {withNotice, "{not json", []string{"NEWTON_RUN=a-1"}},
		"no NEWTON_RUN":       {withNotice, after, nil},
		"unreachable":         {filepath.Join(t.TempDir(), "absent.sock"), after, []string{"NEWTON_RUN=a-1"}},
	} {
		if code, out := afterHook(t, c.sock, c.in, c.env...); code != 0 || out != "" {
			t.Errorf("%s: %d %q", name, code, out)
		}
	}
}

// warningHandler adds a text to the answer of the hook, and counts how often it is asked.
type warningHandler struct {
	refusingHandler
	text  string
	asked []string
}

func (w *warningHandler) Warning(marker string) string {
	w.asked = append(w.asked, marker)
	return w.text
}

// answerOf returns the fields of the answer of the hook.
func answerOf(t *testing.T, out string) map[string]json.RawMessage {
	t.Helper()
	var got struct {
		H map[string]json.RawMessage `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err, out)
	}
	return got.H
}

func TestHookAddsTheWarning(t *testing.T) {
	h := &warningHandler{refusingHandler: refusingHandler{fakeHandler: fakeHandler{token: "t"}}, text: "Contexte trop gros."}
	sock := serve(t, h)
	_, out := hook(t, sock, input, "NEWTON_RUN=a-1")
	got := answerOf(t, out)
	if string(got["additionalContext"]) != `"Contexte trop gros."` || string(got["permissionDecision"]) != `"allow"` {
		t.Fatal(out)
	}
	var upd struct{ Command string }
	json.Unmarshal(got["updatedInput"], &upd)
	if upd.Command != measure.Prefix("/opt/newton", sock, "t")+"ls -l" {
		t.Fatal(upd.Command)
	}
	if len(h.asked) != 1 || h.asked[0] != "a-1" {
		t.Fatal(h.asked)
	}
}

func TestHookWithoutWarning(t *testing.T) {
	sock := serve(t, &warningHandler{refusingHandler: refusingHandler{fakeHandler: fakeHandler{token: "t"}}})
	_, out := hook(t, sock, input, "NEWTON_RUN=a-1")
	if _, ok := answerOf(t, out)["additionalContext"]; ok {
		t.Fatal(out)
	}
}

// A refused command and an unknown run do not use up the warning.
func TestHookKeepsTheWarningForACommandWhichRuns(t *testing.T) {
	refused := &warningHandler{refusingHandler: refusingHandler{fakeHandler: fakeHandler{token: "t"}, deny: "non"}, text: "x"}
	_, out := hook(t, serve(t, refused), input, "NEWTON_RUN=a-1")
	if _, ok := answerOf(t, out)["additionalContext"]; ok || len(refused.asked) != 0 {
		t.Fatal(out, refused.asked)
	}
	unknown := &warningHandler{text: "x"}
	if _, out := hook(t, serve(t, unknown), input, "NEWTON_RUN=a-1"); out != "" || len(unknown.asked) != 0 {
		t.Fatal(out, unknown.asked)
	}
}
