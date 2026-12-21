package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// KillMarked arrête tout processus de l'utilisateur dont l'environnement porte exactement NEWTON_RUN=<mark> :
// ce que l'agent d'une exécution a lancé, même détaché de son groupe (serveur passé par setsid, navigateur).
// Newton lui-même n'est jamais visé. Rend le nombre de processus arrêtés. Sans /proc, ne fait rien.
func KillMarked(mark string) (int, error) {
	if mark == "" {
		return 0, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, nil
	}
	want := []byte("NEWTON_RUN=" + mark)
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
			if bytes.Equal(kv, want) {
				if syscall.Kill(pid, syscall.SIGKILL) == nil {
					killed++
				}
				break
			}
		}
	}
	return killed, nil
}
