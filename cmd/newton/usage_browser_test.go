package main

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"

	"newton/internal/config"
)

// Les données d'usage naissent dans le navigateur (parcours, clics, balises) : elles sont essayées dans un vrai
// Chrome, puis relues dans la base. Newton et le débogage de Chrome prennent des ports
// libres : des essais lancés en même temps ne se gênent pas. L'essai est sauté là où Node (24 ou plus) ou Chrome manquent.
func TestUsageInBrowser(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("essai de navigateur sauté en mode court")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	chrome := ""
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			chrome = path
			break
		}
	}
	if chrome == "" {
		t.Skip("Chrome absent")
	}
	data := t.TempDir()
	base := serve(t, config.Config{DataDir: data, Addr: "127.0.0.1:0", ClaudeBin: buildFake(t, "FAKECLAUDE_SCRIPT_DIR="+scripts(t))})

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/usage.mjs", base, remote(t), chrome, data).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("les données d'usage ne se comportent pas comme attendu :", err)
	}
}
