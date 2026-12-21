package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// agentSettings rend le fichier de réglages passé à chaque agent : les outils de fichiers du CLI (Read, Edit,
// Write, Glob, Grep) n'ont accès ni à la base de Newton, qui contient les tokens, ni aux dossiers des abonnements,
// ni aux identifiants Docker, ni aux données de l'instance réelle quand c'est une instance d'essai qui tourne.
// Une commande Bash n'est pas concernée : seul un isolement par utilisateur ou par conteneur l'empêcherait.
func agentSettings(dataDir, home string) ([]byte, error) {
	paths := []string{
		filepath.Join(dataDir, "agent-settings.json"), filepath.Join(dataDir, "newton.db"), filepath.Join(dataDir, "newton.db-wal"), filepath.Join(dataDir, "newton.db-shm"),
		filepath.Join(dataDir, "subs") + "/**", filepath.Join(dataDir, "docker-config") + "/**",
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
