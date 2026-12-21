// Package testmode prépare l'instance de test de Newton : un scénario joué par le faux CLI,
// où tous les agents réussissent et où le Développeur commite un fichier.
package testmode

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed scenario
var scenario embed.FS

// Prepare écrit le scénario dans <dataDir>/scenario et rend ce dossier, à donner à FAKECLAUDE_SCRIPT_DIR.
// Le faux CLI y compte aussi ses appels : le dossier est recréé à chaque préparation.
func Prepare(dataDir string) (string, error) {
	dir := filepath.Join(dataDir, "scenario")
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	entries, err := fs.ReadDir(scenario, "scenario")
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		b, err := scenario.ReadFile("scenario/" + e.Name())
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), b, 0o600); err != nil {
			return "", err
		}
	}
	return dir, nil
}
