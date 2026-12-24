package web_test

import (
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

func TestUpdateNoticeSwitchesToMain(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s, _ := storetest.Open(filepath.Join(data, "newton.db"))
	t.Cleanup(func() { s.Close() })
	h := web.New(web.Deps{Store: s, Engine: &fakeEngine{data: data}, DataDir: data, Version: "1234567abcdef",
		Update: func() string { return "89abcdef0123" }})
	b := html.UnescapeString(do(h, "GET", "/reglages", nil).Body.String())
	if !strings.Contains(b, "git switch main && git pull && make build") {
		t.Fatal("avis de mise à jour sans git switch main")
	}
}

func TestTestBannerFollowsTempData(t *testing.T) {
	t.Parallel()
	banner := func(temp bool) string {
		data := t.TempDir()
		s, _ := storetest.Open(filepath.Join(data, "newton.db"))
		t.Cleanup(func() { s.Close() })
		h := web.New(web.Deps{Store: s, Engine: &fakeEngine{data: data}, DataDir: data, Test: true, TempData: temp})
		return html.UnescapeString(do(h, "GET", "/projets", nil).Body.String())
	}
	if b := banner(true); !strings.Contains(b, "données effacées à l'arrêt") {
		t.Error("bandeau temporaire changé")
	}
	b := banner(false)
	if strings.Contains(b, "effacées à l'arrêt") || !strings.Contains(b, "conservées") {
		t.Error("bandeau --data inexact")
	}
}

func TestSettingsCachesDockerPing(t *testing.T) {
	// Not parallel: SetDockerTTLForTest changes a package variable.
	sock := filepath.Join(shortDir(t), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var pings atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			pings.Add(1)
		}
		io.WriteString(w, "OK")
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	data := t.TempDir()
	s, _ := storetest.Open(filepath.Join(data, "newton.db"))
	t.Cleanup(func() { s.Close() })
	h := web.New(web.Deps{Store: s, Engine: &fakeEngine{data: data}, DataDir: data, DockerSock: sock})
	for i := 0; i < 2; i++ {
		do(h, "GET", "/reglages", nil)
	}
	if n := pings.Load(); n != 1 {
		t.Fatalf("%d pings pour deux affichages", n)
	}
	defer web.SetDockerTTLForTest(0)()
	do(h, "GET", "/reglages", nil)
	if n := pings.Load(); n != 2 {
		t.Fatalf("%d pings après expiration", n)
	}
}

// shortDir rend un dossier au chemin court : un socket Unix ne dépasse pas ~100 caractères.
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "nw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestBoardListsScoutRuns(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	p, _ := s.CreateProject("boutique", "u", "main")
	url := "/projets/" + strconv.FormatInt(p.ID, 10)
	if b := main(t, do(h, "GET", url, nil).Body.String()); strings.Contains(b, "Exécutions de l'Éclaireur") || strings.Contains(b, "Total") {
		t.Fatal("section affichée sans exécution")
	}
	sub, _ := s.CreateSubscription("a", "tok")
	r1, _ := s.StartProjectRun(p.ID, sub.ID, "eclaireur", "haiku")
	s.FinishRun(r1.ID, "done", store.RunOutcome{DurationMS: 65000, InputTokens: 6, CacheReadTokens: 900, CacheCreationTokens: 94, OutputTokens: 234, CostUSD: 0.1234})
	r2, _ := s.StartProjectRun(p.ID, sub.ID, "eclaireur", "haiku")
	s.FinishRun(r2.ID, "failed", store.RunOutcome{DurationMS: 5000, InputTokens: 10, OutputTokens: 20, CostUSD: 0.5, Error: "plantage"})
	b := main(t, do(h, "GET", url, nil).Body.String())
	for _, want := range []string{"Exécutions de l'Éclaireur", "Éclaireur", "haiku", "1 min 05 s", "1000 / 234", "0,12 $", "échec", "plantage",
		"1 min 10 s", "1010 / 254", "0,62 $"} {
		if !strings.Contains(b, want) {
			t.Errorf("%q absent du Kanban", want)
		}
	}
}
