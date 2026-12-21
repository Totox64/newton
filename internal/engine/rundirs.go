package engine

import (
	"net"
	"os"
	"path/filepath"
	"time"
)

// cleanRunDirs supprime, sous base, les dossiers d'instance (sockets des exécutions) laissés par un Newton
// tué brutalement : ceux dont aucun *.sock n'accepte de connexion, y compris les dossiers vides.
// Le dossier own, celui de l'instance, n'est jamais touché. Une instance en cours qui perdrait son dossier
// vide le recrée à sa prochaine exécution (dockerFor).
func cleanRunDirs(base, own string) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, en := range entries {
		dir := filepath.Join(base, en.Name())
		if !en.IsDir() || filepath.Clean(dir) == filepath.Clean(own) {
			continue
		}
		socks, _ := filepath.Glob(filepath.Join(dir, "*.sock"))
		alive := false
		for _, s := range socks {
			if c, err := net.DialTimeout("unix", s, 500*time.Millisecond); err == nil {
				c.Close()
				alive = true
				break
			}
		}
		if !alive {
			os.RemoveAll(dir)
		}
	}
}
