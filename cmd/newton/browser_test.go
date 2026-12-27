package main

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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
	out, err := browserCommand(t, ctx, node, "testdata/navigateur.mjs", base, remote(t), chrome, data).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("la mise à jour en direct ne se comporte pas comme attendu :", err)
	}
}

// However the browser script ends, the files it chooses in the "new ticket" modal do not outlive it. Each case runs
// TestLiveUpdateInBrowser again in its own process and temporary directory, cuts the script once the files are
// written, then looks at what is left. A fake Chrome is enough, as the cut happens before Chrome starts.
func TestLiveUpdateInBrowserLeavesNoFiles(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("essai de navigateur sauté en mode court")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node absent")
	}
	module, err := filepath.Abs("testdata/cut.mjs")
	if err != nil {
		t.Fatal(err)
	}
	preload := "--import=" + (&url.URL{Scheme: "file", Path: module}).String()

	for _, cut := range []string{"error", "SIGTERM", "SIGKILL", "SIGINT"} {
		t.Run(cut, func(t *testing.T) {
			t.Parallel()
			tmp, bin := t.TempDir(), t.TempDir()
			writeExec(t, filepath.Join(bin, "google-chrome"), "#!/bin/sh\nexit 0\n")
			// The directory of another run, which must stay untouched.
			neighbour := filepath.Join(tmp, "newton-pieces-neighbour")
			if err := os.Mkdir(neighbour, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(neighbour, "erreur.log"), []byte("voisin"), 0o600); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run", "^TestLiveUpdateInBrowser$", "-test.v")
			cmd.Env = append(os.Environ(), unsupervised(t), "TMPDIR="+tmp, "NODE_OPTIONS="+preload, "NEWTON_CUT="+cut,
				"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, runErr := cmd.CombinedOutput()
			t.Logf("\n%s", out)

			witness, err := os.ReadFile(filepath.Join(tmp, "cut-witness"))
			if err != nil {
				if strings.Contains(string(out), "essai de navigateur impossible ici") {
					t.Skip("essai de navigateur impossible ici")
				}
				t.Fatal("le script n'a pas été coupé :", err)
			}
			for _, name := range []string{"erreur.log", "capture.png", "archive.zip"} {
				if !slices.Contains(strings.Split(string(witness), "\n"), name) {
					t.Errorf("%s absent au moment de la coupure : %q", name, witness)
				}
			}
			if runErr == nil {
				t.Error("le test coupé a réussi")
			}
			if cut == "error" && !strings.Contains(string(out), "coupure provoquée par le test") {
				t.Error("le message de l'erreur manque dans la sortie")
			}

			left := leftFiles(tmp, neighbour)
			// On Ctrl-C the test dies without waiting for node, which may still be cleaning up.
			for end := time.Now().Add(10 * time.Second); cut == "SIGINT" && len(left) > 0 && time.Now().Before(end); {
				time.Sleep(100 * time.Millisecond)
				left = leftFiles(tmp, neighbour)
			}
			if len(left) > 0 {
				t.Error("fichiers restants :", left)
			}
			if content, err := os.ReadFile(filepath.Join(neighbour, "erreur.log")); err != nil || string(content) != "voisin" {
				t.Errorf("le dossier voisin a été touché : %q, %v", content, err)
			}
		})
	}
}

// leftFiles lists what the browser script's files left under dir, at any depth, skip excepted.
func leftFiles(dir, skip string) (left []string) {
	// Errors are ignored: entries may vanish while the script is still cleaning up.
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == skip {
			return filepath.SkipDir
		}
		switch name := d.Name(); {
		case strings.HasPrefix(name, "newton-pieces-"), name == "erreur.log", name == "capture.png", name == "archive.zip":
			rel, _ := filepath.Rel(dir, path)
			left = append(left, rel)
		}
		return nil
	})
	return left
}
