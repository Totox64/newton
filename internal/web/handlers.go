package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"newton/internal/store"
	"newton/internal/workflow"
)

const (
	maxDescription = 20_000 // caractères
	maxComment     = 10_000
)

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

type projectView struct {
	store.Project
	Tickets []store.Ticket
}

type homeData struct {
	chrome
	Warning  string // un seul avertissement au plus : aucun abonnement, ou quota atteint
	Projects []projectView
}

func (s *server) homeData(errMsg string) (homeData, error) {
	var data homeData
	var err error
	if data.chrome, _, err = s.frame("Projets", "projets", errMsg); err != nil {
		return data, err
	}
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		return data, err
	}
	switch {
	case len(subs) == 0:
		data.Warning = "Aucun abonnement configuré : les agents ne peuvent pas démarrer. Ajoute-en un dans les réglages."
	case subs[0].ExhaustedUntil > time.Now().Unix():
		data.Warning = "Quota atteint, reprise à " + time.Unix(subs[0].ExhaustedUntil, 0).Format("15:04") + "."
	}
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

// home envoie vers « À traiter » s'il y a quelque chose à traiter, sinon vers « Projets ».
func (s *server) home(w http.ResponseWriter, r *http.Request) {
	items, err := s.pending()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(items) > 0 {
		http.Redirect(w, r, "/a-traiter", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/projets", http.StatusFound)
}

func (s *server) projects(w http.ResponseWriter, _ *http.Request) { s.renderHome(w, http.StatusOK, "") }

// version donne le compteur de changements de la base : les pages ouvertes le lisent pour se mettre à jour.
func (s *server) version(w http.ResponseWriter, _ *http.Request) {
	v, err := s.d.Store.Changes()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(struct {
		V int64 `json:"v"`
	}{v})
}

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
	description := strings.TrimSpace(r.FormValue("description"))
	switch {
	case kind != "feature" && kind != "bug":
		s.renderHome(w, http.StatusUnprocessableEntity, "Type de ticket invalide.")
		return
	case title == "":
		s.renderHome(w, http.StatusUnprocessableEntity, "Le titre du ticket est obligatoire.")
		return
	case utf8.RuneCountInString(description) > maxDescription:
		s.renderHome(w, http.StatusUnprocessableEntity, "La description dépasse 20 000 caractères.")
		return
	}
	t, err := s.d.Store.CreateTicket(p.ID, kind, title, description)
	if err != nil {
		s.renderHome(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.d.Engine.Wake() // le ticket part tout seul, selon les priorités et les limites
	http.Redirect(w, r, "/tickets/"+strconv.FormatInt(t.ID, 10), http.StatusSeeOther)
}

func (s *server) projectAutonomous(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	on, valid := onOff(r.FormValue("on"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !valid {
		s.renderHome(w, http.StatusUnprocessableEntity, "Valeur invalide.")
		return
	}
	if err := s.d.Engine.SetProjectAutonomous(id, on); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.renderHome(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func onOff(v string) (on, valid bool) {
	switch v {
	case "1":
		return true, true
	case "0":
		return false, true
	}
	return false, false
}

type sectionView struct {
	Title, Content string
	Open           bool
}

type ticketData struct {
	chrome
	Ticket     store.Ticket
	Project    store.Project
	Sections   []sectionView
	Pieces     []string
	Question   *store.Question
	Runs       []store.Run
	Gate1      bool // attend la validation de la spec, du design et de l'architecture
	Gate2      bool // attend la validation de la recette
	HasDesign  bool
	CanRetry   bool
	Mode       string // "oui", "non" ou "projet"
	Autonomous bool   // mode effectif
}

var sectionOrder = []struct{ key, title string }{
	{"spec", "Spec"}, {"design", "Design"}, {"architecture", "Architecture"},
	{"developpement", "Développement"}, {"revue", "Revue"}, {"recette", "Recette"},
}

// loadTicket renvoie le ticket désigné par la requête, s'il existe et n'est pas annulé.
func (s *server) loadTicket(r *http.Request) (store.Ticket, bool) {
	id, ok := pathID(r)
	if !ok {
		return store.Ticket{}, false
	}
	t, err := s.d.Store.Ticket(id)
	return t, err == nil && !t.Archived
}

func (s *server) renderTicket(w http.ResponseWriter, status int, t store.Ticket, errMsg string) {
	st := s.d.Store
	frame, _, err := s.frame(t.Title, "", errMsg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := ticketData{chrome: frame, Ticket: t,
		Gate1:    t.State == "validation" && t.Step == "specification",
		Gate2:    t.State == "validation" && t.Step == "recette",
		CanRetry: t.State == "failed",
		Mode:     "projet",
	}
	data.Project, _ = st.Project(t.ProjectID)
	data.Autonomous = workflow.Autonomous(t, data.Project)
	if t.Autonomous != nil {
		data.Mode = "non"
		if *t.Autonomous {
			data.Mode = "oui"
		}
	}
	sections, err := st.Sections(t.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data.HasDesign = sections["design"] != ""
	current := workflow.PartOf(t.Agent)
	for _, p := range sectionOrder {
		content := sections[p.key]
		if content == "" {
			continue
		}
		open := p.key == current ||
			(data.Gate1 && (p.key == "spec" || p.key == "design" || p.key == "architecture")) ||
			(data.Gate2 && p.key == "recette")
		data.Sections = append(data.Sections, sectionView{Title: p.title, Content: content, Open: open})
	}
	if entries, err := os.ReadDir(s.d.Engine.PiecesDir(t.ID)); err == nil {
		for _, e := range entries {
			if !e.IsDir() && safePiece(e.Name()) {
				data.Pieces = append(data.Pieces, e.Name())
			}
		}
	}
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
	s.renderTicket(w, http.StatusOK, t, "")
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
		Agent string `json:"agent"`
	}{t.Step, t.State, t.Agent})
}

// safePiece dit si un nom de pièce jointe est un simple nom de fichier visible.
func safePiece(name string) bool {
	return name != "" && name == filepath.Base(name) && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, `/\`)
}

// piece sert une pièce jointe du ticket. Elle est écrite par un agent : elle est donc servie
// dans un bac à sable, sans pouvoir exécuter de script ni agir sur Newton.
func (s *server) piece(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	name := r.PathValue("fichier")
	if !ok || !safePiece(name) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.d.Engine.PiecesDir(t.ID), name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// act applique une action du moteur à un ticket puis redirige. Une action refusée réaffiche la fiche avec le motif.
func (s *server) act(w http.ResponseWriter, r *http.Request, redirect string, action func(t store.Ticket) error) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := action(t); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			http.NotFound(w, r)
		case errors.Is(err, workflow.ErrNotWaiting):
			s.renderTicket(w, http.StatusUnprocessableEntity, t, "Ce ticket n'est pas en attente de cette action. Son état a peut-être changé entre-temps.")
		default:
			s.renderTicket(w, http.StatusUnprocessableEntity, t, err.Error())
		}
		return
	}
	if redirect == "" {
		redirect = "/tickets/" + strconv.FormatInt(t.ID, 10)
	}
	// Une action lancée depuis une autre page y ramène.
	if back := safeReturn(r.FormValue("retour")); back != "" {
		redirect = back
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

// text lit un champ de saisie libre et vérifie qu'il n'est ni vide ni trop long.
func text(r *http.Request, field, what string) (string, error) {
	v := strings.TrimSpace(r.FormValue(field))
	switch {
	case v == "":
		return "", errors.New(what + " est vide.")
	case utf8.RuneCountInString(v) > maxComment:
		return "", errors.New(what + " dépasse 10 000 caractères.")
	}
	return v, nil
}

func (s *server) answer(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		v, err := text(r, "answer", "La réponse")
		if err != nil {
			return err
		}
		return s.d.Engine.Answer(t.ID, v)
	})
}

func (s *server) validate(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error { return s.d.Engine.Validate(t.ID) })
}

func (s *server) requestChange(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		v, err := text(r, "comment", "Le commentaire")
		if err != nil {
			return err
		}
		return s.d.Engine.RequestChange(t.ID, r.FormValue("part"), v)
	})
}

func (s *server) sendBack(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		v, err := text(r, "comment", "Le commentaire")
		if err != nil {
			return err
		}
		return s.d.Engine.SendBack(t.ID, v)
	})
}

func (s *server) retry(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error { return s.d.Engine.Retry(t.ID) })
}

func (s *server) pause(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		on, valid := onOff(r.FormValue("on"))
		if !valid {
			return errors.New("Valeur invalide.")
		}
		return s.d.Engine.SetPaused(t.ID, on)
	})
}

func (s *server) ticketAutonomous(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error {
		mode := r.FormValue("mode")
		if mode != "oui" && mode != "non" && mode != "projet" {
			return errors.New("Mode autonome invalide.")
		}
		return s.d.Engine.SetTicketAutonomous(t.ID, mode)
	})
}

func (s *server) moveFirst(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "", func(t store.Ticket) error { return s.d.Engine.MoveFirst(t.ID) })
}

func (s *server) cancel(w http.ResponseWriter, r *http.Request) {
	s.act(w, r, "/", func(t store.Ticket) error { return s.d.Engine.Cancel(r.Context(), t.ID) })
}

type settingsData struct {
	chrome
	Notice        string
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
	frame, _, err := s.frame("Réglages", "reglages", errMsg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.render(w, status, "reglages", settingsData{chrome: frame, Notice: notice, Subscriptions: subs})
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
	s.d.Engine.Wake() // des tickets attendaient peut-être un abonnement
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
