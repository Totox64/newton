package web_test

import (
	"html"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/store"
	"newton/internal/web"
)

func TestUpdateNoticeSwitchesToMain(t *testing.T) {
	data := t.TempDir()
	s, _ := store.Open(filepath.Join(data, "newton.db"))
	t.Cleanup(func() { s.Close() })
	h := web.New(web.Deps{Store: s, Engine: &fakeEngine{data: data}, DataDir: data, Version: "1234567abcdef",
		Update: func() string { return "89abcdef0123" }})
	b := html.UnescapeString(do(h, "GET", "/reglages", nil).Body.String())
	if !strings.Contains(b, "git switch main && git pull && make build") {
		t.Fatal("avis de mise à jour sans git switch main")
	}
}

func TestTestBannerFollowsTempData(t *testing.T) {
	banner := func(temp bool) string {
		data := t.TempDir()
		s, _ := store.Open(filepath.Join(data, "newton.db"))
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
