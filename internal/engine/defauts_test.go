package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"newton/internal/engine"
)

// labDaemon est un faux démon Docker : il mémorise les étiquettes des créations, se liste par étiquette et supprime.
type labDaemon struct {
	mu      sync.Mutex
	res     []labRes
	deleted []string
}

type labRes struct {
	kind, id string
	labels   map[string]string
}

func (d *labDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case path == "/_ping":
		w.Write([]byte("OK"))
	case r.Method == "POST" && path == "/containers/create":
		var body struct{ Labels map[string]string }
		json.NewDecoder(r.Body).Decode(&body)
		d.res = append(d.res, labRes{"containers", "nouveau", body.Labels})
		w.WriteHeader(201)
		w.Write([]byte(`{"Id":"nouveau"}`))
	case r.Method == "GET" && path == "/containers/json":
		var f struct{ Label []string }
		json.Unmarshal([]byte(r.URL.Query().Get("filters")), &f)
		k, v, _ := strings.Cut(f.Label[0], "=")
		out := []map[string]any{}
		for _, x := range d.res {
			if x.labels[k] == v {
				out = append(out, map[string]any{"Id": x.id, "Labels": x.labels})
			}
		}
		json.NewEncoder(w).Encode(out)
	case r.Method == "GET" && path == "/networks":
		w.Write([]byte("[]"))
	case r.Method == "GET" && path == "/volumes":
		w.Write([]byte(`{"Volumes":[]}`))
	case r.Method == "DELETE":
		d.deleted = append(d.deleted, path)
		w.WriteHeader(204)
	}
}

func (d *labDaemon) deletedList() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.deleted)
}

func startLab(t *testing.T) (*labDaemon, string) {
	t.Helper()
	sock := filepath.Join(shortTemp(t), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := &labDaemon{}
	srv := &http.Server{Handler: d}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return d, sock
}

// withDocker rend un moteur du banc relié au faux démon.
func (b *bench) withDocker(sock string) *engine.Engine {
	d := b.deps()
	d.DockerSock = sock
	return engine.New(d)
}

func TestDockerForLabelsAndCleans(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	d, dsock := startLab(t)
	e := b.withDocker(dsock)
	env, stop, err := e.DockerForTest(5)
	if err != nil {
		t.Fatal(err)
	}
	sock := strings.TrimPrefix(env[0], "DOCKER_HOST=unix://")
	c := &http.Client{Transport: &http.Transport{DialContext: func(_ context.Context, _, _ string) (net.Conn, error) { return net.Dial("unix", sock) }}}
	r, err := c.Post("http://docker/containers/create", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	stop()
	d.mu.Lock()
	l := d.res[0].labels
	d.mu.Unlock()
	abs, _ := filepath.Abs(b.data)
	if l["newton.data"] != abs || l["newton.run"] != e.MarkForTest(5) {
		t.Fatalf("%v", l)
	}
	if got := d.deletedList(); !slices.Contains(got, "/containers/nouveau") {
		t.Fatalf("%q", got)
	}
}

func TestRecoverSweepsDocker(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	d, dsock := startLab(t)
	abs, _ := filepath.Abs(b.data)
	e := b.withDocker(dsock)
	d.res = []labRes{
		{"containers", "ancien", map[string]string{"newton.data": abs, "newton.run": "vieux-1"}},
		{"containers", "courant", map[string]string{"newton.data": abs, "newton.run": e.MarkForTest(2)}},
		{"containers", "autre", map[string]string{"newton.data": "/ailleurs", "newton.run": "x-1"}},
	}
	if err := e.Recover(); err != nil {
		t.Fatal(err)
	}
	e.Wait()
	got := d.deletedList()
	if len(got) != 1 || got[0] != "/containers/ancien" {
		t.Fatalf("%q", got)
	}
}

func TestRecoverWithoutDockerDoesNotBlock(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	e := b.withDocker(filepath.Join(shortTemp(t), "absent.sock"))
	start := time.Now()
	if err := e.Recover(); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("Recover attend le démon")
	}
	e.Wait()
}

func TestCleanRunDirs(t *testing.T) {
	t.Parallel()
	base := shortTemp(t)
	mk := func(name string) string { p := filepath.Join(base, name); os.MkdirAll(p, 0o700); return p }
	empty, dead, live, own := mk("vide"), mk("mort"), mk("vivant"), mk("propre")
	// Bound but never listening: the file exists and refuses connections. Closing a listener is not enough, a
	// process forked meanwhile by a parallel test would keep it listening for a moment.
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: filepath.Join(dead, "docker-1.sock")}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(live, "docker-2.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	engine.CleanRunDirsForTest(base, own)
	for dir, want := range map[string]bool{empty: false, dead: false, live: true, own: true} {
		if _, err := os.Stat(dir); (err == nil) != want {
			t.Errorf("%s : présent=%v, attendu %v", filepath.Base(dir), err == nil, want)
		}
	}
}

func TestDockerForRecreatesRemovedRunDir(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	_, dsock := startLab(t)
	e := b.withDocker(dsock)
	os.RemoveAll(b.runDir)
	if _, stop, err := e.DockerForTest(1); err != nil {
		t.Fatal(err)
	} else {
		stop()
	}
}

func TestRecoverCleansRunDirs(t *testing.T) {
	// Not parallel: the test changes the environment of the process.
	xdg := shortTemp(t)
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	stale := filepath.Join(xdg, "newton", "ancienne")
	os.MkdirAll(stale, 0o700)
	b := newBench(t)
	d := b.deps()
	d.RunDir = ""
	e := engine.New(d)
	if err := e.Recover(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Fatal("dossier d'instance mort resté")
	}
}

// Without a configured Docker (test instance), the run's proxy answers 503 and closing it logs no error.
func TestDockerForWithoutDocker(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	var logs bytes.Buffer
	d := b.deps()
	d.DockerSock = ""
	d.Log = slog.New(slog.NewTextHandler(&logs, nil))
	env, stop, err := engine.New(d).DockerForTest(1)
	if err != nil {
		t.Fatal(err)
	}
	sock := strings.TrimPrefix(env[0], "DOCKER_HOST=unix://")
	c := &http.Client{Transport: &http.Transport{DialContext: func(_ context.Context, _, _ string) (net.Conn, error) { return net.Dial("unix", sock) }}}
	r, err := c.Post("http://docker/containers/create", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("statut %d", r.StatusCode)
	}
	stop()
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("socket du proxy encore là : %v", err)
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Errorf("erreur au journal : %s", logs.String())
	}
}
