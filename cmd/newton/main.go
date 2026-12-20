// Commande newton : orchestrateur local d'agents Claude Code.
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"newton/internal/config"
	"newton/internal/engine"
	"newton/internal/gitops"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/web"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage : newton serve [--data dossier] [--addr 127.0.0.1:7777]")
		os.Exit(2)
	}
	cfg, err := config.Load(os.Args[2:], os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "newton :", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ready := make(chan string, 1)
	go func() {
		if addr, ok := <-ready; ok {
			fmt.Printf("Newton écoute sur http://%s\n", addr)
		}
	}()
	if err := run(ctx, cfg, ready); err != nil {
		fmt.Fprintln(os.Stderr, "newton :", err)
		os.Exit(1)
	}
}

// run démarre Newton, envoie l'adresse d'écoute réelle sur ready, puis sert jusqu'à l'annulation de ctx.
func run(ctx context.Context, cfg config.Config, ready chan<- string) error {
	defer close(ready)
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("dossier de données : %w", err)
	}
	if err := os.Chmod(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("dossier de données : %w", err)
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "newton.db"))
	if err != nil {
		return err
	}
	defer st.Close()

	eng := engine.New(engine.Deps{Store: st, DataDir: cfg.DataDir, ClaudeBin: cfg.ClaudeBin, Run: runner.Run})
	// Les exécutions coupées par un arrêt précédent rendent leurs tickets relançables.
	if err := eng.Recover(); err != nil {
		return fmt.Errorf("reprise au démarrage : %w", err)
	}

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("écoute sur %s : %w", cfg.Addr, err)
	}
	srv := &http.Server{
		Handler:           web.New(web.Deps{Store: st, Engine: eng, DataDir: cfg.DataDir, Clone: gitops.Clone}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// La boucle du moteur fait avancer les tickets. À l'arrêt, les agents en cours sont arrêtés
	// et la base n'est fermée qu'après leur dernier enregistrement.
	engineCtx, stopEngine := context.WithCancel(context.Background())
	engineDone := make(chan struct{})
	go func() {
		eng.Run(engineCtx)
		close(engineDone)
	}()
	defer func() {
		stopEngine()
		<-engineDone
	}()

	ready <- ln.Addr().String()

	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}
