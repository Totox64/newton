package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"newton/internal/config"
	"newton/internal/quota"
	"newton/internal/rejeu"
	"newton/internal/store"
)

// replay rejoue les commandes enregistrées avec l'ancienne et la nouvelle règle de poids. La base n'est ouverte
// qu'en lecture seule : le rejeu travaille sur une copie temporaire sans secrets, mise au schéma à jour.
func replay(cfg config.Config, out io.Writer) error {
	if cfg.DataDir == "" {
		return errors.New("indique le dossier de données avec --data")
	}
	memory, err := quota.MachineMemory()
	if err != nil {
		return err
	}
	source, err := store.OpenReadOnly(filepath.Join(cfg.DataDir, "newton.db"))
	if err != nil {
		return err
	}
	defer source.Close()
	dir, err := os.MkdirTemp("", "newton-rejeu-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "newton.db")
	if err := source.CopyTo(path); err != nil {
		return err
	}
	copied, err := store.Open(path)
	if err != nil {
		return err
	}
	defer copied.Close()
	result, err := rejeu.Run(copied, cfg.DataDir, runtime.NumCPU(), memory)
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, result.Text())
	return err
}
