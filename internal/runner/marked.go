package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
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
	var uncertain []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		env, err := readEnviron(pid)
		if err != nil {
			continue // processus d'un autre utilisateur, ou déjà terminé
		}
		if len(env) == 0 && !zombie(pid) {
			// Un processus en plein exec montre un environnement vide : on ne peut pas conclure.
			uncertain = append(uncertain, pid)
			continue
		}
		if hasMark(env, mark) && syscall.Kill(pid, syscall.SIGKILL) == nil {
			killed++
		}
	}
	return killed + recheck(mark, uncertain)
}

// Relecture des environnements lus vides : 20 tentatives espacées de 5 ms, pour toute la liste.
const (
	recheckTries = 20
	recheckDelay = 5 * time.Millisecond
)

// recheck relit l'environnement des pid incertains et tue ceux qui portent le marqueur. Un pid est
// abandonné s'il disparaît, devient zombie ou montre un environnement non vide sans le marqueur.
func recheck(mark string, pids []int) int {
	killed := 0
	for try := 0; try < recheckTries && len(pids) > 0; try++ {
		if try > 0 {
			time.Sleep(recheckDelay)
		}
		var still []int
		for _, pid := range pids {
			env, err := readEnviron(pid)
			if err != nil || zombie(pid) {
				continue
			}
			if len(env) == 0 {
				still = append(still, pid)
			} else if hasMark(env, mark) && syscall.Kill(pid, syscall.SIGKILL) == nil {
				killed++
			}
		}
		pids = still
	}
	return killed
}

// zombie dit si le processus est zombie ou introuvable : l'état suit la dernière parenthèse de stat.
func zombie(pid int) bool {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return true
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 || i+2 >= len(b) {
		return true
	}
	return b[i+2] == 'Z' || b[i+2] == 'X'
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
