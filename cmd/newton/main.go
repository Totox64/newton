// Commande newton : orchestrateur local d'agents Claude Code.
package main

import (
	"fmt"
	"net/http"
	"os"

	"newton/internal/config"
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
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "newton :", err)
		os.Exit(1)
	}
	fmt.Printf("Newton écoute sur http://%s\n", cfg.Addr)
	if err := http.ListenAndServe(cfg.Addr, web.New(web.Deps{})); err != nil {
		fmt.Fprintln(os.Stderr, "newton :", err)
		os.Exit(1)
	}
}
