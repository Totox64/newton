// Package web sert les pages de Newton.
package web

import (
	"context"
	"embed"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"newton/internal/dockerproxy"
	"newton/internal/engine"
	"newton/internal/journal"
	"newton/internal/runner"
	"newton/internal/store"
)

// Engine est ce que les pages demandent au moteur. Les actions sont courtes : elles changent
// l'état d'un ticket et réveillent la boucle d'ordonnancement.
type Engine interface {
	Wake()
	Answer(ticketID int64, answer string) error
	// AnswerAll records the answers to all the pending questions of a ticket at once.
	AnswerAll(ticketID int64, answers []store.Answer) error
	Validate(ticketID int64) error
	// TreatFinding has a defect reported by a ticket fixed in that ticket. Without confirmed, it refuses to send the
	// ticket to the Developer at once.
	TreatFinding(ticketID, findingID int64, confirmed bool) error
	ValidateProposal(ticketID int64) error
	RejectProposal(ticketID int64, reason string) error
	RequestChange(ticketID int64, part, comment string) error
	SendBack(ticketID int64, comment string) error
	Retry(ticketID int64) error
	AllowCIFiles(ticketID int64) error
	RedoLaunchSheet(projectID int64) error
	// StartAudit, StartSelection, RetryAudit and AbandonAudit drive the audit of the Newton project.
	StartAudit(projectID int64) error
	StartSelection(projectID int64) error
	RetryAudit(projectID int64) error
	AbandonAudit(projectID int64) error
	SetMergeMethod(projectID int64, method string) error
	SetPaused(ticketID int64, paused bool) error
	SetTicketAutonomous(ticketID int64, mode string) error
	SetProjectAutonomous(projectID int64, on bool) error
	MoveFirst(ticketID int64) error
	// SetTicketPrio sets or removes the PRIO tag of a ticket.
	SetTicketPrio(ticketID int64, on bool) error
	// MoveBefore places a ticket before another one in its column (beforeID 0: at the bottom).
	MoveBefore(ticketID, beforeID int64, step string) error
	Cancel(ctx context.Context, ticketID int64) error
	TestSubscription(ctx context.Context, subscriptionID int64) (runner.Result, error)
	PiecesDir(ticketID int64) string
	// SetShare enregistre la part de machine (pourcentages de CPU et de RAM) et l'applique tout de suite.
	SetShare(cpu, mem int) error
	// SetMaxAgents enregistre le nombre d'agents en même temps et l'applique tout de suite.
	SetMaxAgents(n int) error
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
	// Copy : copie isolée parcourue par l'Auditeur (bandeau).
	Copy bool
	// TempData : les données de l'instance de test sont effacées à l'arrêt.
	TempData bool
	// Mirror copie un dépôt local en dépôt nu (instance de test).
	Mirror func(ctx context.Context, src, dst string) error
	// Version : commit de l'exécutable ("" si inconnu). Update rend le commit plus récent sur main, "" sinon.
	Version string
	Update  func() string
	// Updates pilote la mise à jour de Newton (nul : indisponible, comme sur la copie de l'audit).
	Updates Updates
	// ClaudeCLI est le gardien de la version du CLI Claude (nul : pas de mise à jour, comme en instance de test).
	ClaudeCLI ClaudeCLI
	// Control dit si Newton est en contrôle après une mise à jour : toute action est alors refusée (nul : jamais).
	Control func() bool
	// IsNewton dit si le dépôt donné à l'ajout d'un projet est celui de Newton (nul : jamais).
	IsNewton func(ctx context.Context, address string) bool
	// Usage reçoit les actions de l'utilisateur dans l'interface (nul : aucune collecte).
	Usage UsageSink
	// Log reçoit les erreurs du serveur (slog.Default() si nul). Celles de niveau Error vont aussi au journal technique.
	Log *slog.Logger
	// Now is the clock of the "Mesures" pages, which compute their periods from it; nothing else reads it.
	// Nil means time.Now.
	Now func() time.Time
}

// UsageSink est ce que les pages demandent à l'enregistreur des données d'usage. Record ne bloque jamais.
type UsageSink interface{ Record(store.Usage) }

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

type server struct {
	d       Deps
	started time.Time // démarrage du serveur, compté dans le compteur de changements
	log     *slog.Logger
	jr      *journal.Recorder // nul sans base (tests)
	pages   map[string]*template.Template

	dockerMu sync.Mutex // cache de l'état du Docker réservé : le sonder coûte jusqu'à 2 s
	dockerAt time.Time
	dockerOK bool

	editMu sync.Mutex // one edit of a request at a time: each replaces the folder of the pieces it read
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

// newServer prépare le serveur : son logger recopie les erreurs dans le journal technique (quand il y a une base).
func newServer(d Deps) *server {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	s := &server{d: d, started: time.Now(), log: d.Log, pages: map[string]*template.Template{}}
	if d.Store != nil {
		s.jr = journal.New(d.Store, d.Log)
		s.log = slog.New(journal.Handler(d.Log.Handler(), s.jr))
	}
	return s
}

// New construit le routeur HTTP.
func New(d Deps) http.Handler {
	s := newServer(d)
	for _, page := range []string{"a-traiter", "projets", "kanban", "termines", "ticket", "journal", "reglages", "mesures", "recharger"} {
		s.pages[page] = template.Must(template.New("layout.html").Funcs(funcs).
			ParseFS(templateFS, "templates/layout.html", "templates/actions.html", "templates/"+page+".html"))
	}
	static, _ := fs.Sub(staticFS, "static")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") })
	mux.Handle("GET /static/", noStore(http.StripPrefix("/static/", http.FileServerFS(static))))
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /version", s.version)
	mux.HandleFunc("GET /controle", s.control)
	mux.HandleFunc("GET /a-traiter", s.inbox)
	mux.HandleFunc("GET /projets", s.overview)
	mux.HandleFunc("GET /projets/{id}", s.board)
	mux.HandleFunc("GET /projets/{id}/termines", s.doneList)
	mux.HandleFunc("POST /projets", s.track(fixedAction(store.ActCreerProjet), store.ScreenProjets, s.addProject))
	mux.HandleFunc("POST /projets/{id}/tickets", s.track(fixedAction(store.ActCreerTicket), store.ScreenKanban, s.addTicket))
	mux.HandleFunc("POST /projets/{id}/autonome", s.track(fixedAction(store.ActReglerAutonomeProjet), store.ScreenKanban, s.projectAutonomous))
	mux.HandleFunc("POST /projets/{id}/fusion", s.track(fixedAction(store.ActReglerFusion), store.ScreenKanban, s.mergeMethod))
	mux.HandleFunc("POST /projets/{id}/fiche", s.track(fixedAction(store.ActRefaireFicheLancement), store.ScreenKanban, s.redoLaunchSheet))
	mux.HandleFunc("POST /projets/{id}/poids", s.track(fixedAction(store.ActReglerPoids), store.ScreenKanban, s.projectWeights))
	mux.HandleFunc("POST /projets/{id}/audit", s.track(fixedAction(store.ActLancerAudit), store.ScreenKanban, s.startAudit))
	mux.HandleFunc("POST /projets/{id}/audit/selection", s.track(fixedAction(store.ActLancerSelection), store.ScreenKanban, s.startSelection))
	mux.HandleFunc("POST /projets/{id}/audit/relancer", s.track(fixedAction(store.ActRelancerAudit), store.ScreenKanban, s.retryAudit))
	mux.HandleFunc("POST /projets/{id}/audit/abandonner", s.track(fixedAction(store.ActAbandonnerAudit), store.ScreenKanban, s.abandonAudit))
	mux.HandleFunc("GET /tickets/{id}", s.ticket)
	mux.HandleFunc("GET /tickets/{id}/etat", s.ticketState)
	mux.HandleFunc("GET /tickets/{id}/journal", s.journal)
	mux.HandleFunc("GET /tickets/{id}/pieces/{fichier}", s.piece)
	mux.HandleFunc("GET /tickets/{id}/jointes/{fichier}", s.userPiece)
	mux.HandleFunc("GET /tickets/{id}/auditeur/{fichier}", s.capture)
	mux.HandleFunc("POST /tickets/{id}/repondre", s.track(fixedAction(store.ActRepondre), store.ScreenFiche, s.answer))
	mux.HandleFunc("POST /tickets/{id}/valider", s.track(fixedAction(store.ActValider), store.ScreenFiche, s.validate))
	mux.HandleFunc("POST /tickets/{id}/valider-proposition", s.track(fixedAction(store.ActValiderProposition), store.ScreenFiche, s.validateProposal))
	mux.HandleFunc("POST /tickets/{id}/rejeter-proposition", s.track(fixedAction(store.ActRejeterProposition), store.ScreenFiche, s.rejectProposal))
	mux.HandleFunc("POST /tickets/{id}/modifier", s.track(fixedAction(store.ActDemanderModification), store.ScreenFiche, s.requestChange))
	mux.HandleFunc("POST /tickets/{id}/demande", s.track(fixedAction(store.ActModifierDemande), store.ScreenFiche, s.editRequest))
	mux.HandleFunc("POST /tickets/{id}/renvoyer", s.track(fixedAction(store.ActRenvoyer), store.ScreenFiche, s.sendBack))
	mux.HandleFunc("POST /tickets/{id}/relancer", s.track(fixedAction(store.ActRelancer), store.ScreenFiche, s.retry))
	mux.HandleFunc("POST /tickets/{id}/autoriser-ci", s.track(fixedAction(store.ActAutoriserCI), store.ScreenFiche, s.allowCIFiles))
	mux.HandleFunc("POST /tickets/{id}/pause", s.track(pauseAction, store.ScreenFiche, s.pause))
	mux.HandleFunc("POST /tickets/{id}/autonome", s.track(fixedAction(store.ActReglerAutonomeTicket), store.ScreenFiche, s.ticketAutonomous))
	mux.HandleFunc("POST /tickets/{id}/premier", s.track(fixedAction(store.ActPasserPremier), store.ScreenFiche, s.moveFirst))
	mux.HandleFunc("POST /tickets/{id}/prio", s.track(fixedAction(store.ActReglerPrioTicket), store.ScreenFiche, s.prio))
	mux.HandleFunc("POST /tickets/{id}/deplacer", s.track(fixedAction(store.ActReordonner), store.ScreenKanban, s.move))
	mux.HandleFunc("POST /tickets/{id}/annuler", s.track(fixedAction(store.ActAnnuler), store.ScreenFiche, s.cancel))
	mux.HandleFunc("POST /tickets/{id}/defauts/tickets", s.track(fixedAction(store.ActCreerTicket), store.ScreenFiche, s.ticketsFromFindings))
	mux.HandleFunc("POST /tickets/{id}/defauts/{defaut}/ticket", s.track(fixedAction(store.ActCreerTicket), store.ScreenFiche, s.ticketFromFinding))
	mux.HandleFunc("POST /tickets/{id}/defauts/{defaut}/ecarter", s.track(fixedAction(store.ActEcarterDefaut), store.ScreenFiche, s.dismissFinding))
	mux.HandleFunc("POST /tickets/{id}/defauts/{defaut}/ici", s.track(fixedAction(store.ActTraiterDefautIci), store.ScreenFiche, s.treatFinding))
	mux.HandleFunc("POST /tickets/{id}/defauts/{defaut}/rapprochement", s.track(fixedAction(store.ActRetirerRapprochement), store.ScreenFiche, s.unlinkFinding))
	mux.HandleFunc("GET /mesures", s.measuresRuns)
	mux.HandleFunc("GET /mesures/technique", s.measuresTech)
	mux.HandleFunc("GET /mesures/usage", s.measuresUsage)
	mux.HandleFunc("GET /mesures/poids", s.measuresWeights)
	mux.HandleFunc("POST /usage", s.usageBeacon)
	mux.HandleFunc("GET /reglages", s.settings)
	mux.HandleFunc("POST /reglages/maj", s.track(fixedAction(store.ActReglerMajAuto), store.ScreenReglages, s.setAutoUpdate))
	mux.HandleFunc("POST /reglages/maj/lancer", s.track(fixedAction(store.ActLancerMaj), store.ScreenReglages, s.requestUpdate))
	mux.HandleFunc("POST /reglages/maj/forcer", s.track(fixedAction(store.ActLancerMaj), store.ScreenReglages, s.forceUpdate))
	mux.HandleFunc("POST /reglages/maj/reprendre", s.track(fixedAction(store.ActReprendreLancements), store.ScreenReglages, s.resumeLaunches))
	mux.HandleFunc("POST /reglages/maj/delai", s.track(fixedAction(store.ActReglerMajAuto), store.ScreenReglages, s.setSuspendDelay))
	mux.HandleFunc("POST /reglages/part-machine", s.track(fixedAction(store.ActReglerPartMachine), store.ScreenReglages, s.setMachineShare))
	mux.HandleFunc("POST /reglages/agents", s.track(fixedAction(store.ActReglerLimiteAgents), store.ScreenReglages, s.setMaxAgents))
	mux.HandleFunc("POST /reglages/abonnements", s.track(fixedAction(store.ActAjouterAbonnement), store.ScreenReglages, s.addSubscription))
	mux.HandleFunc("POST /reglages/abonnements/{id}/tester", s.track(fixedAction(store.ActTesterAbonnement), store.ScreenReglages, s.testSubscription))
	mux.HandleFunc("POST /reglages/abonnements/{id}/token", s.track(fixedAction(store.ActRemplacerToken), store.ScreenReglages, s.replaceToken))

	// Newton lance des agents qui exécutent des commandes : une page web ouverte ailleurs
	// ne doit pas pouvoir le piloter, ni par une requête intersite, ni par un nom de domaine
	// qui pointerait vers 127.0.0.1, ni en l'affichant dans un cadre.
	return localOnly(noFraming(s.record500(http.NewCrossOriginProtection().Handler(s.holdDuringControl(staleTabs(mux))))))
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

// noStore interdit au navigateur de garder la réponse : un script ou des styles d'une version ne doivent jamais
// servir à la page d'une autre.
func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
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

// staleTab marque la réponse à un script d'une version antérieure.
type staleTab struct{ http.ResponseWriter }

// staleTabs repère les relectures de page faites par un script d'une version antérieure : un onglet resté ouvert
// pendant une mise à jour. Le script à jour se déclare par X-Newton-Direct ; une navigation n'a pas pour destination
// « empty » et reçoit toujours la page complète.
func staleTabs(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Dest") == "empty" && r.Header.Get("X-Newton-Direct") == "" {
			w = staleTab{w}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) render(w http.ResponseWriter, status int, page string, data any) {
	if _, stale := w.(staleTab); stale {
		page = "recharger" // le contenu neuf resterait inerte sous l'ancien script : seule la demande de rechargement part
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.pages[page].ExecuteTemplate(w, "layout.html", data); err != nil {
		s.log.Error("rendu de page", "page", page, "erreur", err)
	}
}

// body500 est la part du corps d'une réponse 500 recopiée dans le journal technique.
const body500 = 1000

// statusRecorder relève le code de statut et, pour un 500, le début du corps.
type statusRecorder struct {
	http.ResponseWriter
	status int
	body   []byte
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status == http.StatusInternalServerError && len(w.body) < body500 {
		w.body = append(w.body, b[:min(len(b), body500-len(w.body))]...)
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// record500 écrit au journal technique chaque réponse HTTP 500 (méthode, chemin sans requête, début du corps).
func (s *server) record500(next http.Handler) http.Handler {
	if s.jr == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == http.StatusInternalServerError {
			s.jr.ServerError(fmt.Sprintf("HTTP 500 sur %s %s : %s", r.Method, r.URL.Path, strings.TrimSpace(strings.ToValidUTF8(string(rec.body), ""))))
		}
	})
}
