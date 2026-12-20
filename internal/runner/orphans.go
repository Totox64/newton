package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// KillOrphans arrête les processus qu'une instance précédente de Newton a lancés et qui lui ont survécu
// (arrêt brutal). Ils sont reconnus à leur dossier de configuration, placé sous configRoot.
// À n'appeler qu'en tenant le verrou du dossier de données : sinon ce seraient les agents d'une instance vivante.
// Renvoie le nombre de processus arrêtés. Sans /proc, ne fait rien.
func KillOrphans(configRoot string) (int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, nil
	}
	mark := []byte("CLAUDE_CONFIG_DIR=" + filepath.Clean(configRoot) + string(filepath.Separator))
	killed := 0
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		env, err := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		if err != nil {
			continue // processus d'un autre utilisateur, ou déjà terminé
		}
		for _, kv := range bytes.Split(env, []byte{0}) {
			if bytes.HasPrefix(kv, mark) {
				if syscall.Kill(pid, syscall.SIGKILL) == nil {
					killed++
				}
				break
			}
		}
	}
	return killed, nil
}
