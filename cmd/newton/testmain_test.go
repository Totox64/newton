package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Le vrai exécutable de Newton, lancé hors --test, met à jour le « claude » qu'il trouve : les tests qui le
// démarrent (lanceur compris) ne doivent jamais atteindre celui de la machine. Un faux « claude » inerte est donc
// placé en tête du PATH de tout le paquet.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "claude-interdit-")
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	}
	if err == nil {
		err = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
