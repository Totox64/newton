package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store/storetest"
	"newton/internal/update"
	"newton/internal/web"
)

type announced struct{ on atomic.Bool }

func (a *announced) Status() (update.Status, error) {
	if a.on.Load() {
		return update.Status{Phase: update.PhaseStopping}, nil
	}
	return update.Status{}, nil
}
func (a *announced) SetAuto(bool) error { return nil }
func (a *announced) Request() error     { return nil }
func (a *announced) Resume()            {}
func (a *announced) Force(string) error { return nil }
func (a *announced) Revision() int64 {
	if a.on.Load() {
		return 1
	}
	return 0
}

// Une page ouverte pendant un redémarrage se remet à jour seule : essayée dans un vrai Chrome.
func TestUpdatePageInBrowser(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("essai de navigateur sauté en mode court")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	chrome := ""
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if path, err := exec.LookPath(name); err == nil {
			chrome = path
			break
		}
	}
	if chrome == "" {
		t.Skip("Chrome absent")
	}
	data := t.TempDir()
	st, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p, _ := st.CreateProject("newton", "u", "main")
	st.SetLaunch(p.ID, "done", "", "")

	addr := freeAddr(t)
	updates := &announced{}
	var srv *http.Server
	start := func(commit string) error {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		updates.on.Store(false)
		srv = &http.Server{Handler: web.New(web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}),
			DataDir: data, Version: commit, Updates: updates})}
		go srv.Serve(ln)
		return nil
	}
	if err := start("aaa"); err != nil {
		t.Fatal(err)
	}
	defer func() { srv.Close() }()
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		switch r.URL.Path {
		case "/annoncer":
			updates.on.Store(true)
		case "/arreter":
			err = srv.Close()
		case "/demarrer":
			if title := r.URL.Query().Get("ticket"); title != "" {
				_, err = st.CreateTicket(p.ID, "bug", title, "d")
			}
			if err == nil {
				err = start(r.URL.Query().Get("commit"))
			}
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	defer drive.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/maj.mjs", "http://"+addr, drive.URL, chrome).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("la page ne se remet pas à jour comme attendu :", err)
	}
}
