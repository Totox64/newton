// Package copie sert une copie isolée de l'instance, que l'Auditeur parcourt pendant sa passe ergonomie.
//
// La copie est servie par les pages habituelles et un moteur dont la boucle n'est jamais démarrée : ni agent, ni
// intégration, ni nettoyage, ni audit ne partent d'ici. Ni gh ni git push ne sont jamais atteints.
package copie

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"newton/internal/engine"
	"newton/internal/forge"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/web"
)

var errInert = errors.New("action impossible sur la copie isolée de l'audit")

// Open fabrique dans dir, qui ne doit pas exister, une copie de la base src et des pièces des tickets de dataDir,
// sans secret, puis la sert sur addr. stop arrête le serveur et ferme la base ; le dossier reste à supprimer.
func Open(src *store.Store, dataDir, dir, addr string) (stop func(), err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("dossier de la copie : %w", err)
	}
	if err := src.CopyTo(filepath.Join(dir, "newton.db")); err != nil {
		return nil, err
	}
	if err := copyPieces(filepath.Join(dataDir, "pieces"), filepath.Join(dir, "pieces")); err != nil {
		return nil, fmt.Errorf("copie des pièces : %w", err)
	}
	st, err := store.Open(filepath.Join(dir, "newton.db"))
	if err != nil {
		return nil, err
	}
	quiet := slog.New(slog.DiscardHandler)
	eng := engine.New(engine.Deps{Store: st, DataDir: dir, RunDir: filepath.Join(dir, "run"), Log: quiet, NoAutoAudit: true,
		// « Tester » un abonnement est la seule action qui lance le CLI hors de la boucle.
		Run:   func(context.Context, runner.Spec) (runner.Result, error) { return runner.Result{}, errInert },
		Forge: func(string) forge.Forge { return forge.Local{} },
	})
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("écoute de la copie sur %s : %w", addr, err)
	}
	srv := &http.Server{
		// « Ajouter un projet » est la seule action des pages qui agit hors de la base : le clone est refusé.
		Handler: web.New(web.Deps{Store: st, Engine: eng, DataDir: dir, Copy: true, Log: quiet,
			Clone: func(context.Context, string, string) (string, error) { return "", errInert }}),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		srv.Serve(ln)
	}()
	return sync.OnceFunc(func() {
		srv.Close()
		<-served
		eng.Wait()
		st.Close()
	}), nil
}

// copyPieces copie les fichiers ordinaires de src dans dst, sans suivre de lien : un agent écrit dans les pièces.
func copyPieces(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // aucune pièce, ou une pièce retirée pendant la copie
			}
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		case d.Type().IsRegular():
			return copyFile(path, filepath.Join(dst, rel))
		}
		return nil
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
