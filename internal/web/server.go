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
	"sync"
	"time"

	"newton/internal/dockerproxy"
	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
)

// Engine est ce que les pages demandent au moteur. Les actions sont courtes : elles changent
// l'état d'un ticket et réveillent la boucle d'ordonnancement.
type Engine interface {
	Wake()
	Answer(ticketID int64, answer string) error
	Validate(ticketID int64) error
	RequestChange(ticketID int64, part, comment string) error
	SendBack(ticketID int64, comment string) error
	Retry(ticketID int64) error
	AllowCIFiles(ticketID int64) error
	RedoLaunchSheet(projectID int64) error
	SetMergeMethod(projectID int64, method string) error
	SetPaused(ticketID int64, paused bool) error
	SetTicketAutonomous(ticketID int64, mode string) error
	SetProjectAutonomous(projectID int64, on bool) error
	MoveFirst(ticketID int64) error
	Cancel(ctx context.Context, ticketID int64) error
	TestSubscription(ctx context.Context, subscriptionID int64) (runner.Result, error)
	PiecesDir(ticketID int64) string
	// SetShare enregistre la part de machine (pourcentages de CPU et de RAM) et l'applique tout de suite.
	SetShare(cpu, mem int) error
	QuotaStatus() engine.QuotaState
	// Sched rend l'état des points : commandes en cours, file d'attente, dépassement.
	Sched() engine.SchedState
}

// Deps regroupe ce dont les pages ont besoin.
type Deps struct {
	Store   *store.Store
	Engine  Engine
	DataDir string
	// Clone clone un dépôt dans dir et renvoie sa branche par défaut.
	Clone func(ctx context.Context, remoteURL, dir string) (defaultBranch string, err error)
	// DockerSock est le socket du Docker réservé aux agents.
	DockerSock string
	// Test : instance de test (bandeau, dépôts locaux seulement, copiés dans les données avant usage).
	Test bool
	// TempData : les données de l'instance de test sont effacées à l'arrêt.
	TempData bool
	// Mirror copie un dépôt local en dépôt nu (instance de test).
	Mirror func(ctx context.Context, src, dst string) error
	// Version : commit de l'exécutable ("" si inconnu). Update rend le commit plus récent sur main, "" sinon.
	Version string
	Update  func() string
}

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

type server struct {
	d     Deps
	pages map[string]*template.Template

	dockerMu sync.Mutex // cache de l'état du Docker réservé : le sonder coûte jusqu'à 2 s
	dockerAt time.Time
	dockerOK bool
}

// dockerTTL est la durée pendant laquelle l'état du Docker réservé est gardé : un changement
// apparaît sur la page Réglages en moins de 30 secondes.
var dockerTTL = 5 * time.Second

// dockerUp dit si le Docker réservé répond, d'après une valeur gardée dockerTTL.
func (s *server) dockerUp() bool {
	if s.d.DockerSock == "" {
		return false
	}
	s.dockerMu.Lock()
	defer s.dockerMu.Unlock()
	if !s.dockerAt.IsZero() && time.Since(s.dockerAt) < dockerTTL {
		return s.dockerOK
	}
	s.dockerOK = dockerproxy.Available(s.d.DockerSock)
	s.dockerAt = time.Now()
	return s.dockerOK
}

// New construit le routeur HTTP.
func New(d Deps) http.Handler {
	s := &server{d: d, pages: map[string]*template.Template{}}
	for _, page := range []string{"a-traiter", "projets", "kanban", "ticket", "journal", "reglages"} {
		s.pages[page] = template.Must(template.New("layout.html").Funcs(funcs).
			ParseFS(templateFS, "templates/layout.html", "templates/actions.html", "templates/"+page+".html"))
	}
	static, _ := fs.Sub(staticFS, "static")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") })
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /version", s.version)
	mux.HandleFunc("GET /a-traiter", s.inbox)
	mux.HandleFunc("GET /projets", s.overview)
	mux.HandleFunc("GET /projets/{id}", s.board)
	mux.HandleFunc("POST /projets", s.addProject)
	mux.HandleFunc("POST /projets/{id}/tickets", s.addTicket)
	mux.HandleFunc("POST /projets/{id}/autonome", s.projectAutonomous)
	mux.HandleFunc("POST /projets/{id}/fusion", s.mergeMethod)
	mux.HandleFunc("POST /projets/{id}/fiche", s.redoLaunchSheet)
	mux.HandleFunc("POST /projets/{id}/poids", s.projectWeights)
	mux.HandleFunc("GET /tickets/{id}", s.ticket)
	mux.HandleFunc("GET /tickets/{id}/etat", s.ticketState)
	mux.HandleFunc("GET /tickets/{id}/journal", s.journal)
	mux.HandleFunc("GET /tickets/{id}/pieces/{fichier}", s.piece)
	mux.HandleFunc("POST /tickets/{id}/repondre", s.answer)
	mux.HandleFunc("POST /tickets/{id}/valider", s.validate)
	mux.HandleFunc("POST /tickets/{id}/modifier", s.requestChange)
	mux.HandleFunc("POST /tickets/{id}/renvoyer", s.sendBack)
	mux.HandleFunc("POST /tickets/{id}/relancer", s.retry)
	mux.HandleFunc("POST /tickets/{id}/autoriser-ci", s.allowCIFiles)
	mux.HandleFunc("POST /tickets/{id}/pause", s.pause)
	mux.HandleFunc("POST /tickets/{id}/autonome", s.ticketAutonomous)
	mux.HandleFunc("POST /tickets/{id}/premier", s.moveFirst)
	mux.HandleFunc("POST /tickets/{id}/annuler", s.cancel)
	mux.HandleFunc("GET /reglages", s.settings)
	mux.HandleFunc("POST /reglages/part-machine", s.setMachineShare)
	mux.HandleFunc("POST /reglages/abonnements", s.addSubscription)
	mux.HandleFunc("POST /reglages/abonnements/{id}/tester", s.testSubscription)
	mux.HandleFunc("POST /reglages/abonnements/{id}/token", s.replaceToken)

	// Newton lance des agents qui exécutent des commandes : une page web ouverte ailleurs
	// ne doit pas pouvoir le piloter, ni par une requête intersite, ni par un nom de domaine
	// qui pointerait vers 127.0.0.1, ni en l'affichant dans un cadre.
	return localOnly(noFraming(http.NewCrossOriginProtection().Handler(mux)))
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

// pagePolicy est la politique de sécurité des pages : rien ne s'exécute ni ne se charge qui ne vienne de Newton,
// et aucun formulaire ne part ailleurs. C'est la seconde ligne de défense derrière le rendu sûr du texte des agents.
// Les styles en ligne restent permis : le rendu Markdown en pose pour aligner les colonnes d'un tableau.
const pagePolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self'; " +
	"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// noFraming interdit l'affichage de Newton dans un cadre d'une autre page, et pose la politique de sécurité des pages.
func noFraming(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", pagePolicy)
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
