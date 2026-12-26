package web_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// waiting crée un ticket et le met dans l'état donné.
func waiting(t *testing.T, s *store.Store, projectID int64, title, step, state, agent string) store.Ticket {
	t.Helper()
	tk, err := s.CreateTicket(projectID, "feature", title, "d")
	if err != nil {
		t.Fatal(err)
	}
	tk, _ = s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State, x.Agent = step, state, agent })
	return tk
}

func TestHomeRedirects(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	if rec := do(h, "GET", "/", nil); rec.Code != 302 || rec.Header().Get("Location") != "/projets" {
		t.Fatal(rec.Code, rec.Header().Get("Location"))
	}
	p, _ := s.CreateProject("p", "u", "main")
	waiting(t, s, p.ID, "en cours", "developpement", "running", "developpeur")
	if rec := do(h, "GET", "/", nil); rec.Header().Get("Location") != "/projets" {
		t.Fatal("un ticket en cours n'attend rien de l'utilisateur :", rec.Header().Get("Location"))
	}
	waiting(t, s, p.ID, "question", "specification", "question", "analyste")
	if rec := do(h, "GET", "/", nil); rec.Code != 302 || rec.Header().Get("Location") != "/a-traiter" {
		t.Fatal(rec.Code, rec.Header().Get("Location"))
	}
}

func TestVersionChanges(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	read := func() int64 {
		rec := do(h, "GET", "/version", nil)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(rec.Code, rec.Header())
		}
		var v struct{ V int64 }
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatal(err, rec.Body.String())
		}
		return v.V
	}
	a := read()
	if b := read(); b != a {
		t.Fatal("la version bouge sans écriture")
	}
	s.CreateProject("p", "u", "main")
	if b := read(); b == a {
		t.Fatal("la version ne bouge pas après une écriture")
	}
}

func bar(t *testing.T, body string) string {
	t.Helper()
	i, j := strings.Index(body, "<header"), strings.Index(body, "</header>")
	if i < 0 || j < i {
		t.Fatal("barre du haut absente")
	}
	return body[i:j]
}

func TestBarShowsPendingAndSubscription(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	page := func() string { return bar(t, do(h, "GET", "/reglages", nil).Body.String()) }
	b := page()
	if !strings.Contains(b, "À traiter · 0") || !strings.Contains(b, "aucun abonnement") || !strings.Contains(b, `href="/projets"`) || !strings.Contains(b, `href="/a-traiter"`) {
		t.Fatal(b)
	}
	p, _ := s.CreateProject("p", "u", "main")
	waiting(t, s, p.ID, "a", "specification", "validation", "")
	waiting(t, s, p.ID, "b", "revue", "failed", "relecteur")
	waiting(t, s, p.ID, "c", "revue", "running", "relecteur")
	annule := waiting(t, s, p.ID, "d", "recette", "validation", "")
	s.UpdateTicket(annule.ID, func(x *store.Ticket) { x.Archived = true })
	s.CreateSubscription("perso", "sk-secret-123")
	b = page()
	if !strings.Contains(b, "À traiter · 2") || strings.Contains(b, "aucun abonnement") || strings.Contains(b, "quota") {
		t.Fatal(b)
	}
	s.UpdateQuota(1, store.QuotaUpdate{Status: "allowed_warning", FiveHourUtil: 0.91})
	if b = page(); !strings.Contains(b, "bientôt à la limite") {
		t.Fatal(b)
	}
	until := time.Now().Add(time.Hour)
	s.SetExhaustedUntil(1, until.Unix())
	if b = page(); !strings.Contains(b, "perso épuisé, reprise "+until.Format("15:04")) || strings.Contains(b, "agents") {
		// Critère 36 : la barre nomme l'abonnement épuisé, sans dire que les agents sont arrêtés.
		t.Fatal(b)
	}
	s.SetExhaustedUntil(1, time.Now().Add(-time.Hour).Unix())
	if b = page(); strings.Contains(b, "épuisé, reprise") {
		t.Fatal("pause de quota passée encore affichée")
	}
	if strings.Contains(b, "sk-secret-123") {
		t.Fatal("token affiché")
	}
}

func TestBarWarnsForSecondSubscription(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	s.CreateSubscription("essai", "sk-un")
	second, err := s.CreateSubscription("essai 2", "sk-deux")
	if err != nil {
		t.Fatal(err)
	}
	s.UpdateQuota(second.ID, store.QuotaUpdate{Status: "allowed_warning", FiveHourUtil: 0.7, SevenDayUtil: 0.1})
	b := bar(t, do(h, "GET", "/reglages", nil).Body.String())
	for _, want := range []string{`class="sub warn"`, "essai 2 : bientôt à la limite", "5 heures : 70 % · 7 jours : 10 %"} {
		if !strings.Contains(b, want) {
			t.Errorf("manque %q : %s", want, b)
		}
	}
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }
