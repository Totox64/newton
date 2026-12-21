package dockerproxy_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/dockerproxy"
)

// daemon est un faux démon Docker : il crée des conteneurs et des réseaux, et note les suppressions.
type daemon struct {
	mu      sync.Mutex
	next    int
	deleted []string
	missing map[string]bool // suppressions qui rendent 404
}

func (d *daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if i := strings.Index(path[1:], "/"); strings.HasPrefix(path, "/v1.") && i > 0 {
		path = path[i+1:]
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case r.Method == "GET" && path == "/_ping":
		io.WriteString(w, "OK")
	case r.Method == "POST" && (path == "/containers/create" || path == "/networks/create"):
		d.next++
		w.WriteHeader(201)
		fmt.Fprintf(w, `{"Id":"id%d","Warnings":[]}`, d.next)
	case r.Method == "DELETE":
		d.deleted = append(d.deleted, path+"?"+r.URL.RawQuery)
		if d.missing[path] {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(204)
	case path == "/flux":
		fl := w.(http.Flusher)
		for i := 0; i < 3; i++ {
			fmt.Fprintf(w, "morceau %d\n", i)
			fl.Flush()
			time.Sleep(50 * time.Millisecond)
		}
	case path == "/attach":
		conn, buf, _ := w.(http.Hijacker).Hijack()
		buf.WriteString("HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		buf.Flush()
		line, _ := buf.ReadString('\n')
		conn.Write([]byte("écho " + line))
		conn.Close()
	default:
		w.WriteHeader(404)
	}
}

func startDaemon(t *testing.T) (*daemon, string) {
	t.Helper()
	sock := filepath.Join(shortDir(t), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{missing: map[string]bool{}}
	srv := &http.Server{Handler: d}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return d, sock
}

// shortDir rend un dossier au chemin court : un socket Unix ne dépasse pas 108 caractères.
func shortDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "dp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func client(sock string) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
}

func TestProxyRelaysAndRecords(t *testing.T) {
	d, dsock := startDaemon(t)
	psock := filepath.Join(shortDir(t), "p.sock")
	p, err := dockerproxy.Start(psock, dsock)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(psock); fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}
	c := client(psock)
	for _, path := range []string{"/v1.47/containers/create", "/containers/create", "/v1.47/networks/create"} {
		r, err := c.Post("http://docker"+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != 201 || !strings.Contains(string(b), `"Id":"id`) {
			t.Fatal(r.StatusCode, string(b))
		}
	}
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	got := slices.Clone(d.deleted)
	d.mu.Unlock()
	want := []string{"/containers/id1?force=1&v=1", "/containers/id2?force=1&v=1", "/networks/id3?"}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	if _, err := os.Stat(psock); err == nil {
		t.Fatal("socket du proxy resté")
	}
}

func TestProxyStreamsAndUpgrades(t *testing.T) {
	_, dsock := startDaemon(t)
	psock := filepath.Join(shortDir(t), "p.sock")
	p, err := dockerproxy.Start(psock, dsock)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	r, err := client(psock).Get("http://docker/flux")
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(r.Body)
	first, _ := br.ReadString('\n')
	if first != "morceau 0\n" {
		t.Fatal(first)
	}
	r.Body.Close()

	conn, err := net.Dial("unix", psock)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "POST /attach HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: 0\r\n\r\n")
	cr := bufio.NewReader(conn)
	status, _ := cr.ReadString('\n')
	if !strings.Contains(status, "101") {
		t.Fatal(status)
	}
	for {
		l, _ := cr.ReadString('\n')
		if l == "\r\n" || l == "" {
			break
		}
	}
	fmt.Fprint(conn, "bonjour\n")
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if echo, _ := cr.ReadString('\n'); echo != "écho bonjour\n" {
		t.Fatalf("%q", echo)
	}
}

// Review Focus 2 : sans Docker réservé, l'agent reçoit une erreur, jamais un autre démon.
func TestProxyDaemonMissing(t *testing.T) {
	psock := filepath.Join(shortDir(t), "p.sock")
	p, err := dockerproxy.Start(psock, filepath.Join(shortDir(t), "absent.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	r, err := client(psock).Get("http://docker/_ping")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	// Le CLI docker affiche le champ message tel quel : il doit dire quoi faire, et surtout quoi ne pas faire.
	var v struct{ Message string }
	if r.StatusCode != http.StatusServiceUnavailable || json.Unmarshal(b, &v) != nil ||
		!strings.Contains(v.Message, "Docker réservé aux agents") || !strings.Contains(v.Message, "N'utilise pas d'autre Docker") {
		t.Fatal(r.StatusCode, string(b))
	}
}

func TestCloseIgnoresMissing(t *testing.T) {
	d, dsock := startDaemon(t)
	d.missing["/containers/id1"] = true
	psock := filepath.Join(shortDir(t), "p.sock")
	p, _ := dockerproxy.Start(psock, dsock)
	r, _ := client(psock).Post("http://docker/containers/create", "application/json", strings.NewReader("{}"))
	r.Body.Close()
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestAvailable(t *testing.T) {
	_, dsock := startDaemon(t)
	if !dockerproxy.Available(dsock) {
		t.Fatal("démon présent non vu")
	}
	if dockerproxy.Available(filepath.Join(shortDir(t), "absent.sock")) {
		t.Fatal("démon absent vu")
	}
}
