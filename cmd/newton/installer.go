package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"newton/internal/config"
	"newton/internal/lanceur"
	"newton/internal/update"
	"newton/internal/verrou"
)

// install copie l'exécutable en cours dans le dossier de données, le met en service et dit quoi changer au service.
func install(cfg config.Config, out io.Writer) error {
	switch {
	case cfg.Test:
		return errors.New("l'instance de test ne s'installe pas")
	case commit == "":
		return errors.New("exécutable construit sans commit : construis-le avec « make build »")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	d := update.DirOf(cfg.DataDir)
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("dossier de données : %w", err)
	}
	if err := d.Create(); err != nil {
		return err
	}
	unlock, err := verrou.Lock(d.LauncherLock())
	if err != nil {
		return errors.New("un lanceur tourne sur ce dossier de données : arrête le service avant d'installer")
	}
	defer unlock()
	if err := d.Add(commit, exe); err != nil {
		return err
	}
	if err := d.Switch(commit); err != nil {
		return err
	}
	fmt.Fprintf(out, "Version %s installée.\nDans le service, remplace la ligne ExecStart par :\n\nExecStart=%s lanceur --data %s --addr %s\n\nPuis : systemctl --user daemon-reload && systemctl --user restart newton\n",
		commit, d.Link(), cfg.DataDir, cfg.Addr)
	return nil
}

// launch joue « newton lanceur » et rend le code de sortie.
func launch(args []string, cfg config.Config) (int, error) {
	if cfg.Test {
		// Rien à gérer : le lanceur se remplace par l'instance de test.
		exe, err := os.Executable()
		if err != nil {
			return 1, err
		}
		return 1, syscall.Exec(exe, append([]string{exe, "serve"}, args...), os.Environ())
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return lanceur.Run(ctx, lanceur.Options{DataDir: cfg.DataDir, Addr: cfg.Addr, Stdout: os.Stdout, Stderr: os.Stderr})
}
