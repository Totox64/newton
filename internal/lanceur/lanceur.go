// Package lanceur démarre Newton, et reste en vie pendant une mise à jour : c'est lui qui contrôle la nouvelle
// version de l'extérieur et revient à l'ancienne si elle ne marche pas.
package lanceur

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"newton/internal/store"
	"newton/internal/update"
	"newton/internal/verrou"
)

// stopTimeout est le temps laissé à Newton pour s'arrêter avant d'être tué.
const stopTimeout = 30 * time.Second

// Options sont les réglages du lanceur.
type Options struct {
	DataDir string
	Addr    string // adresse d'écoute donnée à Newton
	Stdout  io.Writer
	Stderr  io.Writer
	// ControlTimeout borne le contrôle ; 0 : ControlTimeout.
	ControlTimeout time.Duration
}

type lanceur struct {
	o   Options
	d   update.Dir
	log *slog.Logger
}

// Run fait tourner la version en service jusqu'à l'annulation de ctx, qui arrête Newton, ou jusqu'à la sortie
// de Newton. Il rend le code de sortie à transmettre au service : hors mise à jour, c'est celui de Newton, et
// c'est le service qui relance la même version.
func Run(ctx context.Context, o Options) (int, error) {
	l := &lanceur{o: o, d: update.DirOf(o.DataDir), log: slog.New(slog.NewTextHandler(o.Stderr, nil))}
	if err := os.MkdirAll(o.DataDir, 0o700); err != nil {
		return 1, fmt.Errorf("dossier de données : %w", err)
	}
	if err := l.d.Create(); err != nil {
		return 1, fmt.Errorf("dossier de mise à jour : %w", err)
	}
	unlock, err := verrou.Lock(l.d.LauncherLock())
	if err != nil {
		return 1, fmt.Errorf("un lanceur tourne déjà sur le dossier de données %s", o.DataDir)
	}
	defer unlock()
	if l.d.Current() == "" {
		return 1, errors.New("aucune version installée : lance d'abord « newton installer » (voir le README)")
	}
	if err := l.recoverPending(); err != nil {
		return 1, err
	}
	c, err := l.start(l.d.Current(), false)
	if err != nil {
		return 1, err
	}
	for {
		select {
		case <-ctx.Done():
			c.stop()
			return c.code(), nil
		case <-c.done:
		}
		s, err := l.d.State()
		if err != nil {
			return 1, err
		}
		if c.code() != update.ExitUpdate || s.Pending == nil || ctx.Err() != nil {
			return c.code(), nil
		}
		if c, err = l.switchVersion(ctx, s); err != nil {
			return 1, err
		} else if c == nil {
			return 0, nil
		}
	}
}

// child est un Newton lancé par le lanceur.
type child struct {
	cmd    *exec.Cmd
	lines  io.WriteCloser // entrée standard de Newton, tenue ouverte tant qu'il doit tourner
	done   chan struct{}  // fermé à la sortie du processus
	output tailWriter     // fin de sa sortie d'erreur, pour dire pourquoi il n'a pas démarré
}

func (l *lanceur) start(commit string, control bool) (*child, error) {
	c := &child{done: make(chan struct{})}
	c.cmd = exec.Command(l.d.Exe(commit), "serve", "--data", l.o.DataDir, "--addr", l.o.Addr)
	c.cmd.Env = append(os.Environ(), update.EnvLauncher+"="+strconv.Itoa(os.Getpid()))
	if control {
		c.cmd.Env = append(c.cmd.Env, update.EnvControl+"=1")
	}
	c.cmd.Stdout = l.o.Stdout
	c.cmd.Stderr = io.MultiWriter(l.o.Stderr, &c.output)
	// Un agent resté en vie qui tiendrait la sortie d'erreur ne doit pas retenir le lanceur.
	c.cmd.WaitDelay = 5 * time.Second
	var err error
	if c.lines, err = c.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	if err := c.cmd.Start(); err != nil {
		return nil, fmt.Errorf("démarrage de la version %s : %w", commit, err)
	}
	go func() {
		c.cmd.Wait()
		close(c.done)
	}()
	return c, nil
}

// stop demande l'arrêt propre, puis tue au bout de stopTimeout. Il rend la main processus disparu.
func (c *child) stop() {
	c.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-c.done:
	case <-time.After(stopTimeout):
		c.cmd.Process.Kill()
		<-c.done
	}
}

// code rend le code de sortie d'un processus terminé ; 1 s'il a été tué par un signal.
func (c *child) code() int {
	if code := c.cmd.ProcessState.ExitCode(); code >= 0 {
		return code
	}
	return 1
}

// tailWriter garde la fin de ce qui est écrit. Lu seulement après la sortie du processus.
type tailWriter struct{ b []byte }

func (t *tailWriter) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > store.UpdateOutputKept {
		t.b = t.b[len(t.b)-store.UpdateOutputKept:]
	}
	return len(p), nil
}
