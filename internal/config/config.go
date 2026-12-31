// Package config lit les réglages de lancement de Newton.
package config

import (
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
)

// Config regroupe les réglages de lancement.
type Config struct {
	DataDir    string // dossier de données
	Addr       string // adresse d'écoute, toujours locale
	ClaudeBin  string // exécutable du CLI Claude
	GhBin      string // exécutable du CLI GitHub
	DockerSock string // socket of the Docker daemon reserved for agents; empty: no Docker
	ChromeBin  string // exécutable de Chrome de l'Auditeur ; vide : cherché sur le PATH

	Test     bool // instance de test : faux CLI, abonnement d'essai, dépôts locaux seulement
	TempData bool // instance de test sans dossier donné : dossier temporaire supprimé à l'arrêt

	Commit    string // commit de l'exécutable (inscrit à la construction)
	SourceDir string // dépôt source de Newton (inscrit à la construction)

	// KeepClaude : tenir le CLI Claude à jour. Mis par main() seulement (ni drapeau ni variable) : les tests qui
	// démarrent Newton ne doivent pas mettre à jour le CLI de la machine.
	KeepClaude bool

	// KeepDesignSkill: install the Designer's skill and keep it up to date. Set by main() only, like KeepClaude, and
	// apart from it: the tests which turn KeepClaude on have fake CLIs that would take « plugin » for an agent run.
	KeepDesignSkill bool
}

const (
	defaultAddr = "127.0.0.1:7777"
	testAddr    = "127.0.0.1:7778"
)

// Load lit les drapeaux puis les variables d'environnement. Les drapeaux priment.
func Load(args []string, getenv func(string) string) (Config, error) {
	c := Config{
		DataDir:    getenv("NEWTON_DATA"),
		Addr:       getenv("NEWTON_ADDR"),
		ClaudeBin:  getenv("NEWTON_CLAUDE_BIN"),
		GhBin:      getenv("NEWTON_GH_BIN"),
		DockerSock: getenv("NEWTON_DOCKER_SOCK"),
		ChromeBin:  getenv("NEWTON_CHROME_BIN"),
	}
	fs := flag.NewFlagSet("newton serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	data := fs.String("data", "", "dossier de données")
	addr := fs.String("addr", "", "adresse d'écoute locale")
	test := fs.Bool("test", false, "instance de test")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if *data != "" {
		c.DataDir = *data
	}
	if *addr != "" {
		c.Addr = *addr
	}
	c.Test = *test
	if c.Test && *data == "" {
		// NEWTON_DATA est celle de l'instance réelle (héritée par un agent qui lance une instance de test).
		c.DataDir = ""
	}
	real := filepath.Join(getenv("HOME"), ".local", "share", "newton")
	if x := getenv("XDG_DATA_HOME"); x != "" {
		real = filepath.Join(x, "newton")
	}
	switch {
	case c.DataDir == "" && c.Test:
		c.TempData = true // créé et supprimé par Newton
	case c.DataDir == "":
		c.DataDir = real
	}
	if c.DataDir != "" {
		// Les worktrees et le CLI sont lancés depuis d'autres dossiers : le chemin doit être absolu.
		abs, err := filepath.Abs(c.DataDir)
		if err != nil {
			return Config{}, fmt.Errorf("dossier de données %q : %w", c.DataDir, err)
		}
		c.DataDir = abs
	}
	if c.Test && c.DataDir != "" && sameDir(c.DataDir, real) {
		return Config{}, fmt.Errorf("l'instance de test refuse les données réelles (%s) : donne un autre dossier ou aucun", real)
	}
	if c.Addr == "" {
		c.Addr = defaultAddr
		if c.Test {
			c.Addr = testAddr
		}
	}
	if c.ClaudeBin == "" && !c.Test {
		c.ClaudeBin = "claude" // en test : le faux CLI à côté de Newton, choisi au démarrage
	}
	if c.GhBin == "" {
		c.GhBin = "gh"
	}
	// The test instance gets no default: it must never reach the Docker daemon of the real instance.
	if c.DockerSock == "" && !c.Test {
		runtime := getenv("XDG_RUNTIME_DIR")
		if runtime == "" {
			runtime = filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
		}
		c.DockerSock = filepath.Join(runtime, "newton-docker.sock")
	}
	host, _, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return Config{}, fmt.Errorf("adresse invalide %q : %w", c.Addr, err)
	}
	if host != "127.0.0.1" && host != "::1" && host != "localhost" {
		return Config{}, fmt.Errorf("adresse %q refusée : Newton n'écoute qu'en local", c.Addr)
	}
	return c, nil
}

// sameDir dit si deux chemins désignent le même dossier, liens symboliques résolus quand ils existent.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}
