package web

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"newton/internal/store"
)

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

type projectView struct {
	store.Project
	Tickets []store.Ticket
}

type homeData struct {
	Title    string
	Error    string
	Projects []projectView
}

func (s *server) homeData(errMsg string) (homeData, error) {
	data := homeData{Title: "Projets", Error: errMsg}
	projects, err := s.d.Store.Projects()
	if err != nil {
		return data, err
	}
	for _, p := range projects {
		tickets, err := s.d.Store.TicketsByProject(p.ID)
		if err != nil {
			return data, err
		}
		data.Projects = append(data.Projects, projectView{Project: p, Tickets: tickets})
	}
	return data, nil
}

func (s *server) renderHome(w http.ResponseWriter, status int, errMsg string) {
	data, err := s.homeData(errMsg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.render(w, status, "accueil", data)
}

func (s *server) home(w http.ResponseWriter, _ *http.Request) { s.renderHome(w, http.StatusOK, "") }

func (s *server) addProject(w http.ResponseWriter, r *http.Request) {
	name, remote := strings.TrimSpace(r.FormValue("name")), strings.TrimSpace(r.FormValue("remote_url"))
	if !projectName.MatchString(name) {
		s.renderHome(w, http.StatusUnprocessableEntity, "Nom de projet invalide : minuscules, chiffres et tirets, 40 caractères au plus.")
		return
	}
	if remote == "" {
		s.renderHome(w, http.StatusUnprocessableEntity, "L'adresse du dépôt est obligatoire.")
		return
	}
	dir := filepath.Join(s.d.DataDir, "repos", name)
	// Vérifié avant de cloner : le dossier d'un projet existant ne doit jamais être touché.
	if _, err := os.Stat(dir); err == nil {
		s.renderHome(w, http.StatusUnprocessableEntity, "Un projet porte déjà ce nom.")
		return
	}
	branch, err := s.d.Clone(r.Context(), remote, dir)
	if err != nil {
		s.renderHome(w, http.StatusUnprocessableEntity, "Clone impossible : "+err.Error())
		return
	}
	if _, err := s.d.Store.CreateProject(name, remote, branch); err != nil {
		os.RemoveAll(dir)
		msg := "Création du projet impossible : " + err.Error()
		if errors.Is(err, store.ErrDuplicate) {
			msg = "Un projet porte déjà ce nom."
		}
		s.renderHome(w, http.StatusUnprocessableEntity, msg)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil
}

func (s *server) addTicket(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	p, err := s.d.Store.Project(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	kind, title := r.FormValue("kind"), strings.TrimSpace(r.FormValue("title"))
	if kind != "feature" && kind != "bug" {
		s.renderHome(w, http.StatusUnprocessableEntity, "Type de ticket invalide.")
		return
	}
	if title == "" {
		s.renderHome(w, http.StatusUnprocessableEntity, "Le titre du ticket est obligatoire.")
		return
	}
	t, err := s.d.Store.CreateTicket(p.ID, kind, title, strings.TrimSpace(r.FormValue("description")))
	if err != nil {
		s.renderHome(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	http.Redirect(w, r, "/tickets/"+strconv.FormatInt(t.ID, 10), http.StatusSeeOther)
}

type ticketData struct {
	Title    string
	Error    string
	Ticket   store.Ticket
	Project  store.Project
	Spec     string
	Question *store.Question
	Runs     []store.Run
	CanStart bool
	Poll     bool
}

func (s *server) loadTicket(r *http.Request) (store.Ticket, bool) {
	id, ok := pathID(r)
	if !ok {
		return store.Ticket{}, false
	}
	t, err := s.d.Store.Ticket(id)
	return t, err == nil
}

func (s *server) renderTicket(w http.ResponseWriter, r *http.Request, status int, t store.Ticket, errMsg string) {
	st := s.d.Store
	data := ticketData{Title: t.Title, Error: errMsg, Ticket: t,
		CanStart: t.State == "idle" || t.State == "failed",
		Poll:     t.State == "running" || r.URL.Query().Get("suivi") == "1"}
	data.Project, _ = st.Project(t.ProjectID)
	sections, err := st.Sections(t.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data.Spec = sections["spec"]
	if t.State == "question" {
		if q, open, _ := st.OpenQuestion(t.ID); open {
			data.Question = &q
		}
	}
	data.Runs, _ = st.RunsByTicket(t.ID)
	s.render(w, status, "ticket", data)
}

func (s *server) ticket(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.renderTicket(w, r, http.StatusOK, t, "")
}

func (s *server) ticketState(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Step  string `json:"step"`
		State string `json:"state"`
	}{t.Step, t.State})
}

// background lance une action du moteur sans la lier à la requête, qui se termine avant elle.
func background(what string, ticketID int64, f func(context.Context) error) {
	go func() {
		if err := f(context.Background()); err != nil {
			slog.Warn(what, "ticket", ticketID, "erreur", err)
		}
	}()
}

func (s *server) start(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	background("démarrage", t.ID, func(ctx context.Context) error { return s.d.Engine.Start(ctx, t.ID) })
	http.Redirect(w, r, "/tickets/"+strconv.FormatInt(t.ID, 10)+"?suivi=1", http.StatusSeeOther)
}

func (s *server) answer(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	text := strings.TrimSpace(r.FormValue("answer"))
	if text == "" {
		s.renderTicket(w, r, http.StatusUnprocessableEntity, t, "La réponse est vide.")
		return
	}
	background("réponse", t.ID, func(ctx context.Context) error { return s.d.Engine.Answer(ctx, t.ID, text) })
	http.Redirect(w, r, "/tickets/"+strconv.FormatInt(t.ID, 10)+"?suivi=1", http.StatusSeeOther)
}

type settingsData struct {
	Title         string
	Error, Notice string
	Subscriptions []store.Subscription
}

func (s *server) renderSettings(w http.ResponseWriter, status int, errMsg, notice string) {
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Le token ne quitte jamais le serveur.
	for i := range subs {
		subs[i].Token = ""
	}
	s.render(w, status, "reglages", settingsData{Title: "Réglages", Error: errMsg, Notice: notice, Subscriptions: subs})
}

func (s *server) settings(w http.ResponseWriter, _ *http.Request) {
	s.renderSettings(w, http.StatusOK, "", "")
}

func (s *server) addSubscription(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	token := strings.Join(strings.Fields(r.FormValue("token")), "")
	if name == "" || token == "" {
		s.renderSettings(w, http.StatusUnprocessableEntity, "Le nom et le token sont obligatoires.", "")
		return
	}
	if _, err := s.d.Store.CreateSubscription(name, token); err != nil {
		msg := "Enregistrement impossible."
		if errors.Is(err, store.ErrDuplicate) {
			msg = "Un abonnement porte déjà ce nom."
		}
		s.renderSettings(w, http.StatusUnprocessableEntity, msg, "")
		return
	}
	http.Redirect(w, r, "/reglages", http.StatusSeeOther)
}

func (s *server) testSubscription(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if _, err := s.d.Store.Subscription(id); err != nil {
		http.NotFound(w, r)
		return
	}
	res, err := s.d.Engine.TestSubscription(r.Context(), id)
	switch {
	case err != nil:
		s.renderSettings(w, http.StatusOK, "Essai échoué : "+err.Error(), "")
	case res.IsError:
		s.renderSettings(w, http.StatusOK, "Essai échoué : "+res.Text, "")
	default:
		s.renderSettings(w, http.StatusOK, "", "Abonnement fonctionnel")
	}
}
