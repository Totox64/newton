package measure

import (
	"encoding/json"
	"io"
	"os"
	"strings"
)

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
	marker := ""
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "NEWTON_RUN="); ok {
			marker = v
		}
	}
	if marker == "" {
		return 0
	}
	resp, err := call(sock, Request{Op: "hook", Marker: marker, Command: *ti.Command,
		Background: ti.RunInBackground != nil && *ti.RunInBackground})
	if err != nil || resp.Token == "" {
		return 0
	}
	updated, err := Rewrite(ev.ToolInput, Prefix(self, sock, resp.Token)+*ti.Command)
	if err != nil {
		return 0
	}
	out := map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":      "PreToolUse",
		"permissionDecision": "allow",
		"updatedInput":       updated,
	}}
	b, err := json.Marshal(out)
	if err != nil {
		return 0
	}
	stdout.Write(b)
	return 0
}

// Self rend le chemin de l'exécutable courant, pour la ligne ajoutée.
func Self() string {
	p, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	return p
}
