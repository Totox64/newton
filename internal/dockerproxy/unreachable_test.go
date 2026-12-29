package dockerproxy_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"newton/internal/dockerproxy"
)

// stoppable starts a fake daemon that the test stops itself; stopping it removes its socket.
func stoppable(t *testing.T, h http.HandlerFunc) (*http.Server, net.Listener, string) {
	t.Helper()
	sock := filepath.Join(shortDir(t), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return srv, ln, sock
}

// unreachableSockets returns the three ways a daemon socket can be unreachable.
func unreachableSockets(t *testing.T) map[string]string {
	t.Helper()
	stale := filepath.Join(shortDir(t), "stale.sock")
	// Bound but never listening: the file exists and refuses connections. Closing a listener is not enough, a
	// process forked meanwhile would keep it listening for a moment.
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: stale}); err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"empty path":  "",
		"no file":     filepath.Join(shortDir(t), "absent.sock"),
		"no listener": stale,
	}
}

func startRun(t *testing.T, dsock string) (*dockerproxy.Proxy, string) {
	t.Helper()
	psock := filepath.Join(shortDir(t), "p.sock")
	p, err := dockerproxy.StartLabeled(psock, dsock, labels)
	if err != nil {
		t.Fatal(err)
	}
	return p, psock
}

func TestCloseUnreachableWithoutCreation(t *testing.T) {
	for name, dsock := range unreachableSockets(t) {
		for _, attempt := range []bool{false, true} {
			p, psock := startRun(t, dsock)
			if attempt {
				if r := post(t, psock, "/containers/create", `{}`); r.StatusCode != http.StatusServiceUnavailable {
					t.Fatal(name, r.StatusCode)
				}
			}
			start := time.Now()
			if err := p.Close(context.Background()); err != nil {
				t.Errorf("%s, creation attempted %v: %v", name, attempt, err)
			}
			if d := time.Since(start); d > time.Second {
				t.Errorf("%s: Close took %v", name, d)
			}
			if _, err := os.Stat(psock); err == nil {
				t.Errorf("%s: proxy socket left behind", name)
			}
		}
	}
}

func TestCloseUnreachableAfterCreation(t *testing.T) {
	for _, path := range []string{"/containers/create", "/networks/create", "/volumes/create"} {
		srv, _, dsock := stoppable(t, (&labDaemon{}).ServeHTTP)
		p, psock := startRun(t, dsock)
		if r := post(t, psock, path, `{}`); r.StatusCode != http.StatusCreated {
			t.Fatal(path, r.StatusCode)
		}
		srv.Close()
		if err := p.Close(context.Background()); err == nil {
			t.Errorf("%s: cleanup failure not reported", path)
		}
	}
}

// The daemon got the creation but cut the connection before answering: it may have succeeded.
func TestCloseUnreachableAfterLostCreation(t *testing.T) {
	srv, _, dsock := stoppable(t, func(w http.ResponseWriter, _ *http.Request) {
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	})
	p, psock := startRun(t, dsock)
	post(t, psock, "/containers/create", `{}`)
	srv.Close()
	if err := p.Close(context.Background()); err == nil {
		t.Fatal("cleanup failure not reported")
	}
}

// Close gives up waiting for a creation still running in a daemon that no longer accepts connections.
func TestCloseUnreachableWithCreationInFlight(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	_, ln, dsock := stoppable(t, func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	})
	defer close(release)
	p, psock := startRun(t, dsock)
	go func() {
		if r, err := client(psock).Post("http://docker/containers/create", "application/json", nil); err == nil {
			r.Body.Close()
		}
	}()
	<-started
	ln.Close()
	// The context must stay alive: an expired one would make the lists fail with an error that is always reported.
	defer dockerproxy.SetPendingWaitForTest(100 * time.Millisecond)()
	if err := p.Close(context.Background()); err == nil {
		t.Fatal("cleanup failure not reported")
	}
}

func TestCloseUnreachableAfterRefusedCreation(t *testing.T) {
	srv, _, dsock := stoppable(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	p, psock := startRun(t, dsock)
	if r := post(t, psock, "/containers/create", `{}`); r.StatusCode != http.StatusNotFound {
		t.Fatal(r.StatusCode)
	}
	srv.Close()
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCloseReportsRefusedList(t *testing.T) {
	_, _, dsock := stoppable(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	p, _ := startRun(t, dsock)
	if err := p.Close(context.Background()); err == nil {
		t.Fatal("refused list not reported")
	}
}
