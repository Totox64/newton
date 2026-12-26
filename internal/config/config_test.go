package config_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

func TestLoadTestMode(t *testing.T) {
	base := map[string]string{"HOME": "/h"}
	c, err := config.Load([]string{"--test"}, env(base))
	if err != nil || !c.Test || !c.TempData || c.DataDir != "" || c.Addr != "127.0.0.1:7778" || c.ClaudeBin != "" {
		t.Fatalf("%+v %v", c, err)
	}
	if c, _ := config.Load([]string{"--test", "--addr", "127.0.0.1:7790", "--data", "/tmp/essai"}, env(base)); c.TempData || c.DataDir != "/tmp/essai" || c.Addr != "127.0.0.1:7790" {
		t.Fatalf("%+v", c)
	}
	// Review Focus 4 : jamais les données réelles, ni par drapeau ni par variable.
	for _, c := range []struct {
		args []string
		env  map[string]string
	}{
		{[]string{"--test", "--data", "/h/.local/share/newton"}, base},
		{[]string{"--test", "--data", "/h/.local/share/newton/"}, base},
		{[]string{"--test", "--data", "/x/newton"}, map[string]string{"HOME": "/h", "XDG_DATA_HOME": "/x"}},
	} {
		if _, err := config.Load(c.args, env(c.env)); err == nil || !strings.Contains(err.Error(), "refuse les données réelles") {
			t.Errorf("%v : %v", c.args, err)
		}
	}
	if c, _ := config.Load(nil, env(base)); c.Test || c.Addr != "127.0.0.1:7777" || c.ClaudeBin != "claude" {
		t.Fatalf("%+v", c)
	}
}

// Revue finale : en mode test, NEWTON_DATA (celle de l'instance réelle, héritée par un agent) est ignorée,
// et un lien vers le dossier réel est refusé.
func TestLoadTestModeIgnoresEnvAndSymlinks(t *testing.T) {
	c, err := config.Load([]string{"--test"}, env(map[string]string{"HOME": "/h", "NEWTON_DATA": "/srv/newton-reel"}))
	if err != nil || !c.TempData || c.DataDir != "" {
		t.Fatalf("%+v %v", c, err)
	}
	home := t.TempDir()
	real := filepath.Join(home, ".local", "share", "newton")
	os.MkdirAll(real, 0o700)
	link := filepath.Join(t.TempDir(), "lien")
	os.Symlink(real, link)
	if _, err := config.Load([]string{"--test", "--data", link}, env(map[string]string{"HOME": home})); err == nil {
		t.Fatal("lien vers les données réelles accepté")
	}
}

func TestLoadChromeBin(t *testing.T) {
	c, err := config.Load(nil, env(map[string]string{"HOME": "/h", "NEWTON_CHROME_BIN": "/opt/chrome"}))
	if err != nil || c.ChromeBin != "/opt/chrome" {
		t.Fatalf("%+v %v", c, err)
	}
}

// The test instance never picks a Docker socket by itself; only an explicit NEWTON_DOCKER_SOCK gives it one.
func TestLoadDockerSockTestMode(t *testing.T) {
	const real = "/run/user/1000/newton-docker.sock"
	fallback := filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "newton-docker.sock")
	for _, c := range []struct {
		name string
		args []string
		env  map[string]string
		want string
	}{
		{"test, unset", []string{"--test"}, nil, ""},
		{"test, unset, runtime dir", []string{"--test"}, map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}, ""},
		{"test, empty", []string{"--test"}, map[string]string{"NEWTON_DOCKER_SOCK": ""}, ""},
		{"test, empty, runtime dir", []string{"--test"}, map[string]string{"NEWTON_DOCKER_SOCK": "", "XDG_RUNTIME_DIR": "/run/user/1000"}, ""},
		{"test with data", []string{"--test", "--data", "/tmp/essai"}, map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}, ""},
		{"test, explicit", []string{"--test"}, map[string]string{"NEWTON_DOCKER_SOCK": "/tmp/d.sock"}, "/tmp/d.sock"},
		{"test with data, explicit", []string{"--test", "--data", "/tmp/essai"}, map[string]string{"NEWTON_DOCKER_SOCK": "/tmp/d.sock"}, "/tmp/d.sock"},
		{"test, explicit real socket", []string{"--test"}, map[string]string{"NEWTON_DOCKER_SOCK": real, "XDG_RUNTIME_DIR": "/run/user/1000"}, real},
		{"real, explicit", nil, map[string]string{"NEWTON_DOCKER_SOCK": "/tmp/d.sock", "XDG_RUNTIME_DIR": "/run/user/1000"}, "/tmp/d.sock"},
		{"real, runtime dir", nil, map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}, real},
		{"real, no runtime dir", nil, nil, fallback},
	} {
		m := map[string]string{"HOME": "/h"}
		for k, v := range c.env {
			m[k] = v
		}
		got, err := config.Load(c.args, env(m))
		if err != nil || got.DockerSock != c.want {
			t.Errorf("%s: %q, want %q (%v)", c.name, got.DockerSock, c.want, err)
		}
	}
}
