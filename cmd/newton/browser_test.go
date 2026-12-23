package main

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"

	"newton/internal/config"
)

// La mise à jour en direct vit dans le navigateur : elle est essayée dans un vrai Chrome.
// L'essai est sauté là où Node ou Chrome manquent.
func TestLiveUpdateInBrowser(t *testing.T) {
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

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/navigateur.mjs", base, remote(t), chrome, data).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("la mise à jour en direct ne se comporte pas comme attendu :", err)
	}
}
