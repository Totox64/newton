package web_test

import (
	"bytes"
	"database/sql"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/store"
	"newton/internal/store/storetest"
	"newton/internal/web"
)

// Une réponse 500 laisse un événement « erreur du serveur » sans le token d'abonnement.
func TestHTTP500IsJournaled(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	path := filepath.Join(data, "newton.db")
	s, err := storetest.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.CreateSubscription("a", "sk-ant-secret")
	h := web.New(web.Deps{Store: s, Engine: &fakeEngine{data: data}, DataDir: data})
	// Une seconde connexion casse la table lue par la page Réglages.
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`DROP TABLE machine_share`); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "http://127.0.0.1/reglages?x=sk-ant-secret", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatal(rec.Code, rec.Body.String())
	}
	evs, _ := s.Events()
	if len(evs) != 1 || evs[0].Kind != store.EventErreurServeur || !strings.Contains(evs[0].Message, "HTTP 500 sur GET /reglages : ") {
		t.Fatalf("%+v", evs)
	}
	if strings.Contains(evs[0].Message, "?x") {
		t.Fatal("la requête ne doit pas être journalisée :", evs[0].Message)
	}
}

// Un échec de rendu de page est une erreur du serveur : sortie d'erreur et journal technique.
func TestRenderFailureIsJournaled(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	s, err := storetest.Open(filepath.Join(data, "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	buf := &bytes.Buffer{}
	web.RenderFailure(web.Deps{Store: s, Log: slog.New(slog.NewTextHandler(buf, nil))})
	evs, _ := s.Events()
	if len(evs) != 1 || evs[0].Kind != store.EventErreurServeur || !strings.Contains(evs[0].Message, "rendu de page") {
		t.Fatalf("%+v", evs)
	}
	if !strings.Contains(buf.String(), "level=ERROR") {
		t.Fatal(buf.String())
	}
}
