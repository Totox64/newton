package navigateur

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// stopTimeout borne l'attente de la fin du navigateur.
const stopTimeout = 5 * time.Second

// Remove supprime le dossier d'un audit, après avoir arrêté le navigateur qui s'en sert encore. Chrome a son propre
// groupe de processus, et ses processus ne montrent pas le marqueur de l'exécution dans /proc : ni l'arrêt du
// groupe de l'agent ni celui de ce qu'il a marqué ne les atteignent. Orphelin, il finirait seul en réécrivant son
// profil, donc en recréant le dossier. Sans /proc, seul le dossier est supprimé.
func Remove(dir string) error {
	err := stopBrowsers(dir)
	if e := os.RemoveAll(dir); e != nil {
		err = errors.Join(err, e)
	}
	sweepShortcuts()
	return err
}

// stopBrowsers tue les groupes de processus dont un membre a son profil sous dir, et attend qu'aucun ne vive plus.
func stopBrowsers(dir string) error {
	mark := []byte("--user-data-dir=" + filepath.Join(dir, browserDir) + string(filepath.Separator))
	groups := map[int]bool{}
	own := syscall.Getpgrp()
	for deadline := time.Now().Add(stopTimeout); ; time.Sleep(10 * time.Millisecond) {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return nil
		}
		alive := map[int]int{} // pid -> groupe
		for _, e := range entries {
			pid, err := strconv.Atoi(e.Name())
			if err != nil || pid == os.Getpid() {
				continue
			}
			pgrp, running := group(pid)
			if !running {
				continue
			}
			alive[pid] = pgrp
			cmdline, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
			if err == nil && bytes.Contains(cmdline, mark) && pgrp != own {
				groups[pgrp] = true
			}
		}
		left := 0
		for pid, pgrp := range alive {
			if groups[pgrp] {
				syscall.Kill(pid, syscall.SIGKILL)
				left++
			}
		}
		if left == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("le navigateur ne s'arrête pas")
		}
	}
}

// group rend le groupe d'un processus, et s'il vit encore : un zombie n'écrit plus.
func group(pid int) (pgrp int, running bool) {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, false
	}
	// Après la dernière parenthèse : état, parent, groupe.
	fields := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	if len(fields) < 3 || fields[0] == "Z" || fields[0] == "X" {
		return 0, false
	}
	pgrp, err = strconv.Atoi(fields[2])
	return pgrp, err == nil && pgrp > 1
}
