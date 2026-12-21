package config_test

import (
	"path/filepath"
	"testing"

	"newton/internal/config"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadDefaults(t *testing.T) {
	c, err := config.Load(nil, env(map[string]string{"HOME": "/h"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != "127.0.0.1:7777" || c.DataDir != "/h/.local/share/newton" || c.ClaudeBin != "claude" {
		t.Fatalf("%+v", c)
	}
}

func TestLoadXDGAndOverrides(t *testing.T) {
	c, _ := config.Load(nil, env(map[string]string{"HOME": "/h", "XDG_DATA_HOME": "/x"}))
	if c.DataDir != "/x/newton" {
		t.Fatal(c.DataDir)
	}
	c, _ = config.Load([]string{"--data", "/d", "--addr", "localhost:9000"},
		env(map[string]string{"HOME": "/h", "NEWTON_CLAUDE_BIN": "/bin/fake"}))
	if c.DataDir != "/d" || c.Addr != "localhost:9000" || c.ClaudeBin != "/bin/fake" {
		t.Fatalf("%+v", c)
	}
}

func TestLoadFlagsBeatEnv(t *testing.T) {
	c, err := config.Load([]string{"--data", "/flag"},
		env(map[string]string{"HOME": "/h", "NEWTON_DATA": "/env", "NEWTON_ADDR": "127.0.0.1:8001"}))
	if err != nil || c.DataDir != "/flag" || c.Addr != "127.0.0.1:8001" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestLoadRejectsNonLoopback(t *testing.T) {
	for _, a := range []string{"0.0.0.0:7777", "192.168.1.10:7777", ":7777"} {
		if _, err := config.Load([]string{"--addr", a}, env(map[string]string{"HOME": "/h"})); err == nil {
			t.Fatalf("%s accepté", a)
		}
	}
}

// Un dossier de données relatif casserait les worktrees et le lancement du CLI.
func TestLoadMakesDataDirAbsolute(t *testing.T) {
	for _, args := range [][]string{{"--data", "./data"}, {"--data", "data"}} {
		c, err := config.Load(args, env(map[string]string{"HOME": "/h"}))
		if err != nil || !filepath.IsAbs(c.DataDir) || filepath.Base(c.DataDir) != "data" {
			t.Fatalf("%v: %q %v", args, c.DataDir, err)
		}
	}
	c, _ := config.Load(nil, env(map[string]string{"HOME": "/h", "NEWTON_DATA": "rel/newton"}))
	if !filepath.IsAbs(c.DataDir) {
		t.Fatal(c.DataDir)
	}
}

func TestLoadGhBin(t *testing.T) {
	c, _ := config.Load(nil, env(map[string]string{"HOME": "/h"}))
	if c.GhBin != "gh" {
		t.Fatal(c.GhBin)
	}
	c, _ = config.Load(nil, env(map[string]string{"HOME": "/h", "NEWTON_GH_BIN": "/bin/fakegh"}))
	if c.GhBin != "/bin/fakegh" {
		t.Fatal(c.GhBin)
	}
}

func TestLoadDockerSock(t *testing.T) {
	c, _ := config.Load(nil, env(map[string]string{"HOME": "/h", "XDG_RUNTIME_DIR": "/run/user/1000"}))
	if c.DockerSock != "/run/user/1000/newton-docker.sock" {
		t.Fatal(c.DockerSock)
	}
	c, _ = config.Load(nil, env(map[string]string{"HOME": "/h", "NEWTON_DOCKER_SOCK": "/tmp/d.sock"}))
	if c.DockerSock != "/tmp/d.sock" {
		t.Fatal(c.DockerSock)
	}
}
