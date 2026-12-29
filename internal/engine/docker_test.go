package engine_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"newton/internal/store"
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

// cleanupErrors returns the server errors about the containers of a run.
func cleanupErrors(t *testing.T, b *bench) []string {
	t.Helper()
	var out []string
	for _, ev := range eventsOf(t, b.s, store.EventErreurServeur) {
		if strings.Contains(ev.Message, "suppression des conteneurs de l'exécution") {
			out = append(out, ev.Message)
		}
	}
	return out
}

func TestNoServerErrorWithoutDocker(t *testing.T) {
	t.Parallel()
	stale := filepath.Join(shortTemp(t), "stale.sock")
	// Bound but never listening: the file exists and refuses connections. Closing a listener is not enough, a
	// process forked meanwhile by a parallel test would keep it listening for a moment.
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: stale}); err != nil {
		t.Fatal(err)
	}
	for name, dsock := range map[string]string{
		"empty path":  "",
		"no file":     filepath.Join(shortTemp(t), "absent.sock"),
		"no listener": stale,
	} {
		b := newBench(t)
		_, stop, err := b.withDocker(dsock).DockerForTest(1)
		if err != nil {
			t.Fatal(err)
		}
		stop()
		if got := cleanupErrors(t, b); len(got) != 0 {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestServerErrorWhenDockerDiesAfterCreation(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	dsock := filepath.Join(shortTemp(t), "d.sock")
	ln, err := net.Listen("unix", dsock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: &labDaemon{}}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	env, stop, err := b.withDocker(dsock).DockerForTest(1)
	if err != nil {
		t.Fatal(err)
	}
	sock := strings.TrimPrefix(env[0], "DOCKER_HOST=unix://")
	c := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return net.Dial("unix", sock) }}}
	r, err := c.Post("http://docker/containers/create", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	srv.Close()
	stop()
	if got := cleanupErrors(t, b); len(got) != 1 {
		t.Fatalf("%q", got)
	}
}

// Project runs (Scout, audit) go through projectrun.go, not through the ticket path.
func TestProjectRunNoServerErrorWithoutDocker(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.sheetless()
	b.f.set("eclaireur", out(""))
	b.drain()
	if n := len(b.f.callsOf("eclaireur")); n != 1 {
		t.Fatal("Éclaireur calls:", n)
	}
	if got := cleanupErrors(t, b); len(got) != 0 {
		t.Fatalf("%q", got)
	}
}
