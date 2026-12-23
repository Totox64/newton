package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

var (
	commitAttr = regexp.MustCompile(` data-commit="[^"]*"`)
	dated      = regexp.MustCompile(`(/static/newton\.(?:js|css))\?v=[^"]*`)
)

// formerNewton fait passer le serveur courant pour celui d'edb9df5 : son script, des pages sans version, des fichiers
// statiques gardables, et aucune distinction entre une relecture par script et une navigation.
func formerNewton(next http.Handler, script []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/static/newton.js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Write(script)
			return
		}
		r.Header.Del("Sec-Fetch-Dest")
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		for name, values := range rec.Header() {
			w.Header()[name] = values
		}
		body := rec.Body.String()
		if strings.HasPrefix(r.URL.Path, "/static/") {
			w.Header().Del("Cache-Control")
		} else if strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
			body = dated.ReplaceAllString(commitAttr.ReplaceAllString(body, ""), "$1")
			w.Header().Del("Content-Length")
		}
		w.WriteHeader(rec.Code)
		io.WriteString(w, body)
	})
}

// Un onglet resté ouvert pendant une mise à jour ne présente jamais un bouton inerte : essayé dans un vrai Chrome.
func TestStaleTabInBrowser(t *testing.T) {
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
	script, err := os.ReadFile("testdata/newton-edb9df5.js")
	if err != nil {
		t.Fatal(err)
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
	var srv *http.Server
	var reread atomic.Int64 // relectures de page reçues par le serveur « entre »
	// start remplace le serveur en service. mode : « ancien » (edb9df5), « courant » (version commit) ou « entre » :
	// les pages viennent de la version commit, mais /version répond encore pour la version seen, comme lorsque le
	// serveur est remplacé entre les deux lectures d'un onglet.
	start := func(mode, commit, seen string) error {
		if srv != nil {
			if err := srv.Close(); err != nil {
				return err
			}
		}
		deps := web.Deps{Store: st, Engine: engine.New(engine.Deps{Store: st, DataDir: data}), DataDir: data, Version: commit}
		if mode == "entre" {
			deps.Update = func() string { return "fffffff" } // la barre du haut de cette version diffère
		}
		h := web.New(deps)
		switch mode {
		case "ancien":
			h = formerNewton(h, script)
		case "entre":
			inner := h
			h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/version" {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"v":1,"commit":%q}`, seen)
					return
				}
				if r.Header.Get("X-Newton-Direct") != "" {
					reread.Add(1)
				}
				inner.ServeHTTP(w, r)
			})
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		srv = &http.Server{Handler: h}
		go srv.Serve(ln)
		return nil
	}
	if err := start("ancien", "", ""); err != nil {
		t.Fatal(err)
	}
	defer func() { srv.Close() }()
	drive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var err error
		switch r.URL.Path {
		case "/serveur":
			err = start(q.Get("mode"), q.Get("commit"), q.Get("vu"))
		case "/ticket":
			_, err = st.CreateTicket(p.ID, "bug", q.Get("titre"), "d")
		case "/relectures":
			fmt.Fprint(w, reread.Load())
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	}))
	defer drive.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/onglet.mjs", "http://"+addr, drive.URL, chrome).CombinedOutput()
	t.Logf("\n%s", out)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 77 {
		t.Skip("essai de navigateur impossible ici")
	}
	if err != nil {
		t.Fatal("un onglet resté ouvert ne se comporte pas comme attendu :", err)
	}
}
