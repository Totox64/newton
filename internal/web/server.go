// Package web sert les pages de Newton.
package web

import (
	"context"
	"embed"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"

	"newton/internal/runner"
	"newton/internal/store"
)

// Engine est ce que les pages demandent au moteur.
type Engine interface {
	Start(ctx context.Context, ticketID int64) error
	Answer(ctx context.Context, ticketID int64, answer string) error
	TestSubscription(ctx context.Context, subscriptionID int64) (runner.Result, error)
}

// Deps regroupe ce dont les pages ont besoin.
type Deps struct {
	Store   *store.Store
	Engine  Engine
	DataDir string
	// Clone clone un dépôt dans dir et renvoie sa branche par défaut.
	Clone func(ctx context.Context, remoteURL, dir string) (defaultBranch string, err error)
}

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

type server struct {
	d     Deps
	pages map[string]*template.Template
}

// New construit le routeur HTTP.
func New(d Deps) http.Handler {
	s := &server{d: d, pages: map[string]*template.Template{}}
	for _, page := range []string{"accueil", "ticket", "reglages"} {
		s.pages[page] = template.Must(template.New("layout.html").Funcs(funcs).
			ParseFS(templateFS, "templates/layout.html", "templates/"+page+".html"))
	}
	static, _ := fs.Sub(staticFS, "static")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") })
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("POST /projets", s.addProject)
	mux.HandleFunc("POST /projets/{id}/tickets", s.addTicket)
	mux.HandleFunc("GET /tickets/{id}", s.ticket)
	mux.HandleFunc("GET /tickets/{id}/etat", s.ticketState)
	mux.HandleFunc("POST /tickets/{id}/demarrer", s.start)
	mux.HandleFunc("POST /tickets/{id}/repondre", s.answer)
	mux.HandleFunc("GET /reglages", s.settings)
	mux.HandleFunc("POST /reglages/abonnements", s.addSubscription)
	mux.HandleFunc("POST /reglages/abonnements/{id}/tester", s.testSubscription)

	// Newton lance des agents qui exécutent des commandes : une page web ouverte ailleurs
	// ne doit pas pouvoir le piloter, ni par une requête intersite ni par un nom de domaine
	// qui pointerait vers 127.0.0.1.
	return localOnly(http.NewCrossOriginProtection().Handler(mux))
}

// localOnly refuse les requêtes dont l'hôte demandé n'est pas la machine locale.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(r.Host); err == nil {
			host = h
		}
		if host != "127.0.0.1" && host != "localhost" && host != "::1" && host != "[::1]" {
			http.Error(w, "Newton ne répond qu'en local", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) render(w http.ResponseWriter, status int, page string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.pages[page].ExecuteTemplate(w, "layout.html", data); err != nil {
		slog.Error("rendu de page", "page", page, "erreur", err)
	}
}
