package measure

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

// pidPoll est l'intervalle entre deux lectures de /proc.
const pidPoll = 25 * time.Millisecond

// statFields returns the fields of /proc/<pid>/stat that follow the command name: state, parent, group, session…
func statFields(pid int) ([]string, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return nil, err
	}
	s := string(b)
	i := strings.LastIndex(s, ")")
	if i < 0 {
		return nil, errors.New("stat illisible")
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 20 {
		return nil, errors.New("stat illisible")
	}
	return f, nil
}

// stat lit l'heure de démarrage et l'état d'un processus dans /proc/<pid>/stat.
func stat(pid int) (start string, state byte, err error) {
	f, err := statFields(pid)
	if err != nil {
		return "", 0, err
	}
	return f[19], f[0][0], nil
}

// WaitPid attend la fin d'un processus qui n'est pas un fils de Newton. Le processus est reconnu à son heure
// de démarrage : un pid réutilisé par un autre processus compte comme fini. Un zombie est fini. Rend une
// erreur si ctx est annulé avant.
func WaitPid(ctx context.Context, pid int) error {
	start, state, err := stat(pid)
	if err != nil || state == 'Z' || state == 'X' {
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pidPoll):
		}
		s, st, err := stat(pid)
		if err != nil || s != start || st == 'Z' || st == 'X' {
			return nil
		}
	}
}
