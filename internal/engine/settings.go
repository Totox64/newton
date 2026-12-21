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
		filepath.Join(dataDir, "newton.db"), filepath.Join(dataDir, "newton.db-wal"), filepath.Join(dataDir, "newton.db-shm"),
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

// settingsFile écrit une fois le fichier de réglages des agents dans le dossier de données et rend son chemin.
func (e *Engine) settingsFile() (string, error) {
	e.settingsOnce.Do(func() {
		home, err := os.UserHomeDir()
		if err != nil {
			e.settingsErr = err
			return
		}
		b, err := agentSettings(e.d.DataDir, home)
		if err != nil {
			e.settingsErr = err
			return
		}
		path := filepath.Join(e.d.DataDir, "agent-settings.json")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			e.settingsErr = err
			return
		}
		e.settingsErr = os.Chmod(path, 0o600)
		e.settingsPath = path
	})
	return e.settingsPath, e.settingsErr
}
