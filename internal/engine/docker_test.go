package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunGetsDockerHost(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.ticket(t, "feature", "Filtre")
	var during bool
	b.f.do("analyste", func(string) {
		for _, c := range b.f.callsOf("analyste") {
			for _, kv := range c.Env {
				if sock, ok := strings.CutPrefix(kv, "DOCKER_HOST=unix://"); ok {
					_, err := os.Stat(sock)
					during = err == nil
				}
			}
		}
	})
	b.drain()
	c := b.f.callsOf("analyste")[0]
	var host, config string
	for _, kv := range c.Env {
		if v, ok := strings.CutPrefix(kv, "DOCKER_HOST=unix://"); ok {
			host = v
		}
		if v, ok := strings.CutPrefix(kv, "DOCKER_CONFIG="); ok {
			config = v
		}
	}
	if host == "" || !strings.HasSuffix(host, ".sock") || !during {
		t.Fatalf("DOCKER_HOST %q (socket présent pendant l'exécution : %v)", host, during)
	}
	if _, err := os.Stat(host); err == nil {
		t.Fatal("socket du proxy resté après l'exécution")
	}
	if config != filepath.Join(b.data, "docker-config") {
		t.Fatal(config)
	}
	if fi, err := os.Stat(config); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatal("dossier DOCKER_CONFIG :", err)
	}
}
