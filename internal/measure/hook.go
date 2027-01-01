package measure

import (
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// CLITimeout is the timeout written into every Bash call, and the ceiling given to the CLI in the settings of the
// agents. At the end of its timeout the CLI moves a command to the background: this one is far above the longest
// Newton lets a command run, so that never happens.
const CLITimeout = 2 * time.Hour

// envValue rend la dernière valeur d'une variable dans environ, "" si absente.
func envValue(environ []string, name string) string {
	value := ""
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value = v
		}
	}
	return value
}

// Rewrite returns tool_input with « command » changed and « timeout » set to CLITimeout: updatedInput replaces the
// whole object, the other fields (description, run_in_background, unknown fields) are copied as they are, an absent
// one stays absent.
func Rewrite(toolInput json.RawMessage, command string) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(toolInput, &fields); err != nil {
		return nil, err
	}
	b, err := json.Marshal(command)
	if err != nil {
		return nil, err
	}
	fields["command"] = b
	fields["timeout"] = json.RawMessage(strconv.FormatInt(CLITimeout.Milliseconds(), 10))
	return json.Marshal(fields)
}

// Hook est le programme appelé par le CLI avant chaque commande Bash : il lit l'entrée JSON, demande à Newton
// (socket sock) un jeton, et répond « allow » avec la commande précédée de la ligne qui annonce son début.
// A text Newton has for the agent goes in « additionalContext », which leaves the command as it is.
// When Newton refuses the command, it answers « deny » with Newton's message instead, and the command does not run.
// Dans tous les cas d'échec (entrée illisible, Newton injoignable, exécution inconnue) il ne rend rien et le
// CLI exécute la commande d'origine. Il rend toujours 0 : le code 2 bloquerait la commande.
func Hook(stdin io.Reader, stdout io.Writer, sock string, environ []string, self string) int {
	in, err := io.ReadAll(io.LimitReader(stdin, 64<<20))
	if err != nil {
		return 0
	}
	var ev struct {
		ToolName  string          `json:"tool_name"`
		ToolUseID string          `json:"tool_use_id"`
		ToolInput json.RawMessage `json:"tool_input"`
	}
	if json.Unmarshal(in, &ev) != nil || len(ev.ToolInput) == 0 {
		return 0
	}
	var ti struct {
		Command         *string `json:"command"`
		RunInBackground *bool   `json:"run_in_background"`
	}
	if json.Unmarshal(ev.ToolInput, &ti) != nil || ti.Command == nil {
		return 0
	}
	marker := envValue(environ, "NEWTON_RUN")
	if marker == "" {
		return 0
	}
	resp, err := call(sock, Request{Op: "hook", Marker: marker, Command: *ti.Command, Use: ev.ToolUseID,
		Background: ti.RunInBackground != nil && *ti.RunInBackground})
	if err != nil {
		return 0
	}
	if resp.Deny != "" {
		decide(stdout, map[string]any{"permissionDecision": "deny", "permissionDecisionReason": resp.Deny})
		return 0
	}
	if resp.Token == "" {
		return 0
	}
	updated, err := Rewrite(ev.ToolInput, Prefix(self, sock, resp.Token)+*ti.Command)
	if err != nil {
		return 0
	}
	decision := map[string]any{"permissionDecision": "allow", "updatedInput": updated}
	if resp.Context != "" {
		decision["additionalContext"] = resp.Context
	}
	decide(stdout, decision)
	return 0
}

// AfterHook is the program the CLI calls after each Bash command, whether it succeeded or failed: it asks Newton
// whether it has something to tell about this command, and gives it to the agent next to the result. It writes nothing
// otherwise, and in every case of failure: the output of the command is never changed. It always returns 0.
func AfterHook(stdin io.Reader, stdout io.Writer, sock string, environ []string) int {
	in, err := io.ReadAll(io.LimitReader(stdin, 64<<20))
	if err != nil {
		return 0
	}
	var ev struct {
		Event     string `json:"hook_event_name"`
		ToolUseID string `json:"tool_use_id"`
	}
	marker := envValue(environ, "NEWTON_RUN")
	if json.Unmarshal(in, &ev) != nil || ev.Event == "" || ev.ToolUseID == "" || marker == "" {
		return 0
	}
	resp, err := call(sock, Request{Op: "after", Marker: marker, Use: ev.ToolUseID})
	if err != nil || resp.Notice == "" {
		return 0
	}
	b, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": ev.Event, "additionalContext": resp.Notice}})
	if err != nil {
		return 0
	}
	stdout.Write(b)
	return 0
}

// decide writes the answer of the PreToolUse hook.
func decide(stdout io.Writer, decision map[string]any) {
	decision["hookEventName"] = "PreToolUse"
	b, err := json.Marshal(map[string]any{"hookSpecificOutput": decision})
	if err != nil {
		return
	}
	stdout.Write(b)
}

// Self rend le chemin de l'exécutable courant, pour la ligne ajoutée.
func Self() string {
	p, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	return p
}
