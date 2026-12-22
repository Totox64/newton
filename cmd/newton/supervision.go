package main

import (
	"bufio"
	"io"
	"os"
	"strconv"

	"newton/internal/update"
)

// supervision est ce que Newton reçoit de son lanceur.
type supervision struct {
	control bool      // démarrage en contrôle : rien ne part ni n'est accepté avant la confirmation
	lines   io.Reader // tube tenu par le lanceur : « confirme », puis sa fermeture arrête Newton
}

// supervisionFromEnv rend nil si Newton n'a pas été démarré par un lanceur. Les variables sont retirées de
// l'environnement : une instance lancée par un agent ne doit pas se croire sous le lanceur.
func supervisionFromEnv() *supervision {
	pid, control := os.Getenv(update.EnvLauncher), os.Getenv(update.EnvControl) == "1"
	os.Unsetenv(update.EnvLauncher)
	os.Unsetenv(update.EnvControl)
	if pid != strconv.Itoa(os.Getppid()) {
		return nil
	}
	return &supervision{control: control, lines: os.Stdin}
}

// watch lit le tube du lanceur jusqu'à sa fermeture.
func (s *supervision) watch(confirm, closed func()) {
	scanner := bufio.NewScanner(s.lines)
	for scanner.Scan() {
		if scanner.Text() == update.ConfirmLine {
			confirm()
		}
	}
	closed()
}
