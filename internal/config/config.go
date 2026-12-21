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
	DockerSock string // socket du Docker réservé aux agents
}

const defaultAddr = "127.0.0.1:7777"

// Load lit les drapeaux puis les variables d'environnement. Les drapeaux priment.
func Load(args []string, getenv func(string) string) (Config, error) {
	c := Config{
		DataDir:    getenv("NEWTON_DATA"),
		Addr:       getenv("NEWTON_ADDR"),
		ClaudeBin:  getenv("NEWTON_CLAUDE_BIN"),
		GhBin:      getenv("NEWTON_GH_BIN"),
		DockerSock: getenv("NEWTON_DOCKER_SOCK"),
	}
	fs := flag.NewFlagSet("newton serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	data := fs.String("data", "", "dossier de données")
	addr := fs.String("addr", "", "adresse d'écoute locale")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if *data != "" {
		c.DataDir = *data
	}
	if *addr != "" {
		c.Addr = *addr
	}
	if c.DataDir == "" {
		if x := getenv("XDG_DATA_HOME"); x != "" {
			c.DataDir = filepath.Join(x, "newton")
		} else {
			c.DataDir = filepath.Join(getenv("HOME"), ".local", "share", "newton")
		}
	}
	// Les worktrees et le CLI sont lancés depuis d'autres dossiers : le chemin doit être absolu.
	abs, err := filepath.Abs(c.DataDir)
	if err != nil {
		return Config{}, fmt.Errorf("dossier de données %q : %w", c.DataDir, err)
	}
	c.DataDir = abs
	if c.Addr == "" {
		c.Addr = defaultAddr
	}
	if c.ClaudeBin == "" {
		c.ClaudeBin = "claude"
	}
	if c.GhBin == "" {
		c.GhBin = "gh"
	}
	if c.DockerSock == "" {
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
