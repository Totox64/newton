package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// maxPasses borne les passages de KillMarked : un superviseur qui relance son serveur peut créer un enfant
// à un pid déjà passé, d'où de nouveaux passages tant que le précédent a arrêté quelque chose.
const maxPasses = 5

// afterPass est un crochet de test, appelé après chaque passage (numéro à partir de 1). Nil en production.
var afterPass func(int)

// readEnviron lit l'environnement d'un processus. Variable pour permettre au test de simuler une lecture vide.
var readEnviron = func(pid int) ([]byte, error) {
	return os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
}

// KillMarked arrête tout processus de l'utilisateur dont NEWTON_RUN contient mark (liste séparée par des
// virgules, élément exact) : ce que l'agent d'une exécution a lancé, même détaché de son groupe
// (serveur passé par setsid, navigateur). Newton lui-même n'est jamais visé. Recommence tant qu'un passage
// a arrêté quelque chose, 5 passages au plus. Rend le nombre de processus arrêtés. Sans /proc, ne fait rien.
func KillMarked(mark string) (int, error) {
	if mark == "" {
		return 0, nil
	}
	total := 0
	for pass := 1; pass <= maxPasses; pass++ {
		n := killPass(mark)
		total += n
		if afterPass != nil {
			afterPass(pass)
		}
		if n == 0 {
			break
		}
	}
	return total, nil
}

// killPass fait un passage dans /proc et rend le nombre de processus arrêtés.
func killPass(mark string) int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	killed := 0
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		env, err := readEnviron(pid)
		if err != nil {
			continue // processus d'un autre utilisateur, ou déjà terminé
		}
		if hasMark(env, mark) && syscall.Kill(pid, syscall.SIGKILL) == nil {
			killed++
		}
	}
	return killed
}

// hasMark dit si l'environnement porte NEWTON_RUN avec mark comme élément de la liste.
func hasMark(env []byte, mark string) bool {
	for _, kv := range bytes.Split(env, []byte{0}) {
		if v, ok := bytes.CutPrefix(kv, []byte("NEWTON_RUN=")); ok {
			for _, m := range bytes.Split(v, []byte{','}) {
				if string(m) == mark {
					return true
				}
			}
		}
	}
	return false
}
