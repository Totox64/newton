package mesures

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/measure"
)

type fakeServer struct {
	marker string
	args   []string
	resp   measure.Response
}

func (f *fakeServer) Hook(context.Context, string, string, bool) string { return "" }
func (f *fakeServer) Start(string, int)                                 {}
func (f *fakeServer) Mesures(marker string, args []string) measure.Response {
	f.marker, f.args = marker, args
	return f.resp
}

func shortSock(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ms")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return filepath.Join(d, "h.sock")
}

func call(sock string, env []string, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = Client(sock, args, env, &o, &e)
	return code, o.String(), e.String()
}

func TestClientRelaysAnswerWithInnermostMarker(t *testing.T) {
	sock := shortSock(t)
	ln, _ := net.Listen("unix", sock)
	srv := &fakeServer{resp: measure.Response{Out: "données\n", Err: "avertissement", Code: 0}}
	done := make(chan struct{})
	go func() { measure.Serve(ln, srv); close(done) }()
	defer func() { ln.Close(); <-done }()
	code, out, errOut := call(sock, []string{"X=1", "NEWTON_RUN=a-1,b-2"}, "tokens", "--json")
	if code != 0 || out != "données\n" || errOut != "avertissement\n" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if srv.marker != "b-2" || strings.Join(srv.args, " ") != "tokens --json" {
		t.Fatalf("%q %v", srv.marker, srv.args)
	}
	srv.resp = measure.Response{Err: "refus", Code: 3}
	if code, out, errOut = call(sock, []string{"NEWTON_RUN=b-2"}, "journal"); code != 3 || out != "" || errOut != "refus\n" {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}

func TestClientWithoutRunIsRefused(t *testing.T) {
	for _, sock := range []string{shortSock(t), ""} {
		code, out, errOut := call(sock, []string{"PATH=/bin"}, "journal")
		if code == 0 || out != "" || !strings.Contains(errOut, "se lance depuis un agent de Newton") {
			t.Fatalf("%d %q %q", code, out, errOut)
		}
	}
	// Lancée directement (sans socket), même avec NEWTON_RUN : refus.
	if code, out, errOut := call("", []string{"NEWTON_RUN=a-1"}, "journal"); code == 0 || out != "" || !strings.Contains(errOut, "se lance depuis un agent de Newton") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}

func TestClientHelpAndSyntaxWorkWithoutNewton(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent.sock")
	if code, out, _ := call(absent, nil, "--aide"); code != 0 || !strings.HasPrefix(out, "usage : newton mesures") {
		t.Fatalf("%d %q", code, out)
	}
	if code, out, errOut := call(absent, nil); code == 0 || out != "" || !strings.Contains(errOut, "usage : newton mesures") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if code, out, errOut := call(absent, []string{"NEWTON_RUN=a-1"}, "tokens", "--par", "x"); code != CodeUsage || out != "" || !strings.Contains(errOut, "--par") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
}

// Critère 22 : Newton absent ou muet, un message sur stderr, rien sur stdout, un code non nul en 5 secondes au plus.
func TestClientNewtonUnreachable(t *testing.T) {
	env := []string{"NEWTON_RUN=a-1"}
	start := time.Now()
	code, out, errOut := call(filepath.Join(t.TempDir(), "absent.sock"), env, "journal")
	if code == 0 || out != "" || !strings.Contains(errOut, "Newton ne répond pas") || time.Since(start) > 5*time.Second {
		t.Fatalf("%d %q %q %s", code, out, errOut, time.Since(start))
	}
	sock := shortSock(t)
	ln, _ := net.Listen("unix", sock)
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	start = time.Now()
	code, out, errOut = call(sock, env, "journal")
	if d := time.Since(start); code == 0 || out != "" || !strings.Contains(errOut, "Newton ne répond pas") || d > 5*time.Second {
		t.Fatalf("%d %q %q %s", code, out, errOut, d)
	}
}
