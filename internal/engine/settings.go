package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"newton/internal/measure"
)

// HookTimeout est le délai du hook PreToolUse des commandes Bash, écrit dans les réglages en secondes : 24 heures.
// Il dépasse de loin les 600 s par défaut du CLI, car une commande peut attendre des points libres dans la file
// de Newton. Seule une attente de 11 minutes a été éprouvée par essai (design, section 17).
const HookTimeout = measure.HookTimeout

// afterHookTimeout is the timeout of the hook that follows a Bash command: well above the few seconds it can take.
const afterHookTimeout = 10 * time.Second

// shellQuote met un mot entre guillemets simples pour le shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// withBashHook ajoute aux réglages les hooks limités à l'outil Bash : before est la ligne de commande du hook
// PreToolUse, after celle du hook appelé après la commande, qu'elle ait réussi (PostToolUse) ou échoué
// (PostToolUseFailure).
// It also raises the ceiling of the Bash timeout of the CLI to the value the hook writes into every call.
func withBashHook(settings []byte, before, after string) ([]byte, error) {
	var v map[string]any
	if err := json.Unmarshal(settings, &v); err != nil {
		return nil, err
	}
	v["env"] = map[string]any{"BASH_MAX_TIMEOUT_MS": strconv.FormatInt(measure.CLITimeout.Milliseconds(), 10)}
	bash := func(command string, timeout time.Duration) []any {
		return []any{map[string]any{
			"matcher": "Bash",
			"hooks":   []any{map[string]any{"type": "command", "command": command, "timeout": int(timeout / time.Second)}},
		}}
	}
	v["hooks"] = map[string]any{"PreToolUse": bash(before, HookTimeout),
		"PostToolUse": bash(after, afterHookTimeout), "PostToolUseFailure": bash(after, afterHookTimeout)}
	return json.MarshalIndent(v, "", "  ")
}

// agentSettings rend le fichier de réglages passé à chaque agent : les outils de fichiers du CLI (Read, Edit,
// Write, Glob, Grep) n'ont accès ni à la base de Newton, qui contient les tokens, ni aux dossiers des abonnements,
// ni aux identifiants Docker, ni aux données de l'instance réelle quand c'est une instance d'essai qui tourne.
// Une commande Bash n'est pas concernée : seul un isolement par utilisateur ou par conteneur l'empêcherait.
func agentSettings(dataDir, home string) ([]byte, error) {
	paths := []string{
		filepath.Join(dataDir, "agent-settings.json"), filepath.Join(dataDir, "newton.db"), filepath.Join(dataDir, "newton.db-wal"), filepath.Join(dataDir, "newton.db-shm"),
		filepath.Join(dataDir, "subs") + "/**", filepath.Join(dataDir, "docker-config") + "/**",
		filepath.Join(dataDir, "audit", "donnees") + "/**", // copie parcourue par l'Auditeur : par le navigateur seul
		filepath.Join(home, ".config", "newton-essai") + "/**",
	}
	if real := filepath.Join(home, ".local", "share", "newton"); filepath.Clean(dataDir) != real {
		paths = append(paths, real+"/**")
	}
	var deny []string
	for _, p := range paths {
		// « // » : chemin absolu dans la syntaxe des règles de Claude Code.
		deny = append(deny, "Read(/"+p+")", "Edit(/"+p+")")
	}
	return json.MarshalIndent(map[string]any{"permissions": map[string]any{"deny": deny}}, "", "  ")
}

// settingsFile écrit le fichier de réglages des agents dans le dossier de données et rend son chemin.
// Le chemin n'est gardé qu'en cas de succès : après une erreur, l'exécution suivante réessaie.
func (e *Engine) settingsFile() (string, error) {
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	if e.settingsPath != "" {
		return e.settingsPath, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	b, err := agentSettings(e.d.DataDir, home)
	if err != nil {
		return "", err
	}
	self, sock := shellQuote(e.d.Self), shellQuote(e.measure.sock)
	b, err = withBashHook(b, self+" hook "+sock, self+" after-hook "+sock)
	if err != nil {
		return "", err
	}
	path := filepath.Join(e.d.DataDir, "agent-settings.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", err
	}
	e.settingsPath = path
	return path, nil
}
