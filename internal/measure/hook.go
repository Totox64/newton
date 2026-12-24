package measure

import (
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Délais de l'outil Bash du CLI, sans réglage par l'environnement.
const (
	bashDefaultTimeout = 120 * time.Second
	bashMaxTimeout     = 600 * time.Second
)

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

// envDuration lit une variable en millisecondes ; def si absente, illisible ou non positive.
func envDuration(environ []string, name string, def time.Duration) time.Duration {
	ms, err := strconv.ParseInt(envValue(environ, name), 10, 64)
	if err != nil || ms <= 0 {
		return def
	}
	return time.Duration(ms) * time.Millisecond
}

// bashTimeout rend le délai réel d'un appel Bash, comme le CLI le calcule : le « timeout » demandé, sinon le délai
// par défaut, le tout borné par le plafond. Un « timeout » illisible vaut le délai par défaut.
func bashTimeout(toolInput json.RawMessage, environ []string) time.Duration {
	def := envDuration(environ, "BASH_DEFAULT_TIMEOUT_MS", bashDefaultTimeout)
	ceiling := max(envDuration(environ, "BASH_MAX_TIMEOUT_MS", bashMaxTimeout), def)
	var ti struct {
		Timeout float64 `json:"timeout"`
	}
	if json.Unmarshal(toolInput, &ti) != nil || ti.Timeout <= 0 {
		return def
	}
	if ti.Timeout >= float64(ceiling.Milliseconds()) {
		return ceiling
	}
	return time.Duration(ti.Timeout * float64(time.Millisecond))
}

// Rewrite rend tool_input avec la seule clé « command » changée : updatedInput remplace tout l'objet, les autres
// champs (description, timeout, run_in_background, champs inconnus) sont recopiés tels quels, un champ absent
// reste absent.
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
	return json.Marshal(fields)
}

// Hook est le programme appelé par le CLI avant chaque commande Bash : il lit l'entrée JSON, demande à Newton
// (socket sock) un jeton, et répond « allow » avec la commande précédée de la ligne qui annonce son début.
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
	resp, err := call(sock, Request{Op: "hook", Marker: marker, Command: *ti.Command,
		Background: ti.RunInBackground != nil && *ti.RunInBackground,
		TimeoutMS:  bashTimeout(ev.ToolInput, environ).Milliseconds()})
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
	decide(stdout, map[string]any{"permissionDecision": "allow", "updatedInput": updated})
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
