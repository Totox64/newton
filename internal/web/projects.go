package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"newton/internal/store"
)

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

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil
}

// boardSteps sont les colonnes du Kanban, dans l'ordre.
var boardSteps = []string{"backlog", "specification", "developpement", "revue", "recette", "integration", "termine"}

// needsAgent dit si un ticket attend qu'un agent le prenne.
func needsAgent(t store.Ticket) bool {
	return t.State == "idle" && !t.Paused && stepRank[t.Step] < stepRank["integration"]
}

// cardState donne l'état court d'un ticket sur sa carte, et la classe qui le colore.
func cardState(t store.Ticket, quotaUntil int64) (label, class string) {
	switch kind := pendingKind(t); {
	case t.State == "running" && t.Step == "integration":
		return "● intégration", "run"
	case t.State == "running":
		return "● " + agentName(t.Agent), "run"
	case kind == "cifiles":
		return "⏸ fichiers de CI", "wait"
	case kind == "question":
		return "? question", "wait"
	case kind == "spec":
		return "⏸ spec à valider", "wait"
	case kind == "recette":
		return "⏸ recette à valider", "wait"
	case kind == "arrete" || kind == "nocommit":
		return "✕ arrêté", "stop"
	case t.Paused:
		return "en pause", "muted"
	case quotaUntil != 0 && needsAgent(t):
		return "⏳ quota, reprise " + hour(quotaUntil), "muted"
	case t.Step == "integration" && t.State == "ci":
		return "⏳ CI en cours", "run"
	case t.Step == "integration" && t.State == "idle":
		return "→ intégration", "muted"
	case t.Step == "termine":
		return "✓ fusionné", "run"
	}
	return "", ""
}

type overviewRow struct {
	Project  store.Project
	Counts   []int // un nombre par colonne, de Backlog à Intégration
	Now      string
	NowClass string
}

type overviewData struct {
	chrome
	Warning string
	Rows    []overviewRow
	Form    projectForm
}

type projectForm struct{ Name, RemoteURL string }

// renderOverview affiche la vue d'ensemble : une ligne par projet.
func (s *server) renderOverview(w http.ResponseWriter, status int, errMsg string, form projectForm) {
	st := s.d.Store
	frame, items, err := s.frame("Projets", "projets", errMsg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := overviewData{chrome: frame, Form: form}
	data.Path = "/projets"
	subs, err := st.Subscriptions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(subs) == 0 {
		data.Warning = "Aucun abonnement configuré : les agents ne peuvent pas démarrer."
	}
	until := quotaUntil(subs, time.Now())
	projects, err := st.Projects()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	waitingUser := map[int64]int{}
	for _, it := range items {
		waitingUser[it.Ticket.ProjectID]++
	}
	for _, p := range projects {
		tickets, err := st.TicketsByProject(p.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		row := overviewRow{Project: p, Counts: make([]int, len(boardSteps)-1), Now: "—", NowClass: "muted"}
		running, queued := 0, 0
		for _, t := range tickets {
			if i := stepRank[t.Step]; i < len(row.Counts) {
				row.Counts[i]++
			}
			if t.State == "running" {
				running++
			}
			if needsAgent(t) {
				queued++
			}
		}
		switch n := waitingUser[p.ID]; {
		case running == 1:
			row.Now, row.NowClass = "● 1 agent actif", "run"
		case running > 1:
			row.Now, row.NowClass = fmt.Sprintf("● %d agents actifs", running), "run"
		case until != 0 && queued > 0:
			row.Now, row.NowClass = "⏳ quota, reprise "+hour(until), "muted"
		case n > 0:
			row.Now, row.NowClass = fmt.Sprintf("%d à traiter", n), "wait"
		}
		data.Rows = append(data.Rows, row)
	}
	s.render(w, status, "projets", data)
}

func (s *server) overview(w http.ResponseWriter, _ *http.Request) {
	s.renderOverview(w, http.StatusOK, "", projectForm{})
}

func (s *server) addProject(w http.ResponseWriter, r *http.Request) {
	form := projectForm{Name: strings.TrimSpace(r.FormValue("name")), RemoteURL: strings.TrimSpace(r.FormValue("remote_url"))}
	refuse := func(msg string) { s.renderOverview(w, http.StatusUnprocessableEntity, msg, form) }
	if !projectName.MatchString(form.Name) {
		refuse("Nom de projet invalide : minuscules, chiffres et tirets, 40 caractères au plus.")
		return
	}
	if form.RemoteURL == "" {
		refuse("L'adresse du dépôt est obligatoire.")
		return
	}
	if s.d.Test && !filepath.IsAbs(form.RemoteURL) && !strings.HasPrefix(form.RemoteURL, "file://") {
		refuse("L'instance de test n'accepte que des dépôts locaux (chemin absolu ou file://) : rien n'est poussé ailleurs.")
		return
	}
	dir := filepath.Join(s.d.DataDir, "repos", form.Name)
	// Vérifié avant de cloner : le dossier d'un projet existant ne doit jamais être touché.
	if _, err := os.Stat(dir); err == nil {
		refuse("Un projet porte déjà ce nom.")
		return
	}
	if s.d.Test {
		// L'instance de test pousse dans une copie gardée dans ses données, jamais dans le dépôt donné.
		mirror := filepath.Join(s.d.DataDir, "mirrors", form.Name+".git")
		if err := s.d.Mirror(r.Context(), form.RemoteURL, mirror); err != nil {
			refuse("Copie du dépôt impossible : " + err.Error())
			return
		}
		form.RemoteURL = mirror
	}
	branch, err := s.d.Clone(r.Context(), form.RemoteURL, dir)
	if err != nil {
		refuse("Clone impossible : " + err.Error())
		return
	}
	p, err := s.d.Store.CreateProject(form.Name, form.RemoteURL, branch)
	if err != nil {
		os.RemoveAll(dir)
		msg := "Création du projet impossible : " + err.Error()
		if errors.Is(err, store.ErrDuplicate) {
			msg = "Un projet porte déjà ce nom."
		}
		refuse(msg)
		return
	}
	http.Redirect(w, r, "/projets/"+strconv.FormatInt(p.ID, 10), http.StatusSeeOther)
}

type boardCard struct {
	Ticket       store.Ticket
	State, Class string
}

type boardColumn struct {
	Step  string
	Cards []boardCard
}

type ticketForm struct{ Kind, Title, Description string }

type boardData struct {
	chrome
	Project store.Project
	Columns []boardColumn
	Form    ticketForm
	Total   int
	// ScoutRuns : exécutions de l'Éclaireur, sans ticket ; vide s'il n'y en a pas.
	ScoutRuns RunTable
}

// renderBoard affiche le Kanban d'un projet.
func (s *server) renderBoard(w http.ResponseWriter, status int, p store.Project, errMsg string, form ticketForm) {
	frame, _, err := s.frame(p.Name, "projets", errMsg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	tickets, err := s.d.Store.TicketsByProject(p.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	subs, err := s.d.Store.Subscriptions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	until := quotaUntil(subs, time.Now())
	scoutRuns, err := s.d.Store.RunsByProject(p.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := boardData{chrome: frame, Project: p, Form: form, Total: len(tickets)}
	data.Path = "/projets/" + strconv.FormatInt(p.ID, 10)
	if len(scoutRuns) > 0 {
		data.ScoutRuns = runRows(scoutRuns)
	}
	for _, step := range boardSteps {
		col := boardColumn{Step: step}
		for _, t := range tickets {
			if t.Step == step {
				label, class := cardState(t, until)
				col.Cards = append(col.Cards, boardCard{Ticket: t, State: label, Class: class})
			}
		}
		data.Columns = append(data.Columns, col)
	}
	s.render(w, status, "kanban", data)
}

// loadProject renvoie le projet désigné par la requête.
func (s *server) loadProject(r *http.Request) (store.Project, bool) {
	id, ok := pathID(r)
	if !ok {
		return store.Project{}, false
	}
	p, err := s.d.Store.Project(id)
	return p, err == nil
}

func (s *server) board(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.renderBoard(w, http.StatusOK, p, "", ticketForm{})
}

func (s *server) addTicket(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	form := ticketForm{Kind: r.FormValue("kind"), Title: strings.TrimSpace(r.FormValue("title")),
		Description: strings.TrimSpace(r.FormValue("description"))}
	refuse := func(msg string) { s.renderBoard(w, http.StatusUnprocessableEntity, p, msg, form) }
	switch {
	case form.Kind != "feature" && form.Kind != "bug":
		refuse("Type de ticket invalide.")
		return
	case form.Title == "":
		refuse("Le titre du ticket est obligatoire.")
		return
	case utf8.RuneCountInString(form.Title) > maxTitle:
		refuse("Le titre dépasse 200 caractères.")
		return
	case utf8.RuneCountInString(form.Description) > maxDescription:
		refuse("La description dépasse 20 000 caractères.")
		return
	}
	t, err := s.d.Store.CreateTicket(p.ID, form.Kind, form.Title, form.Description)
	if err != nil {
		refuse(err.Error())
		return
	}
	s.d.Engine.Wake() // le ticket part tout seul, selon les priorités et les limites
	http.Redirect(w, r, "/tickets/"+strconv.FormatInt(t.ID, 10), http.StatusSeeOther)
}

func (s *server) projectAutonomous(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	on, valid := onOff(r.FormValue("on"))
	if !valid {
		s.renderBoard(w, http.StatusUnprocessableEntity, p, "Valeur invalide.", ticketForm{})
		return
	}
	if err := s.d.Engine.SetProjectAutonomous(p.ID, on); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.renderBoard(w, http.StatusUnprocessableEntity, p, err.Error(), ticketForm{})
		return
	}
	http.Redirect(w, r, "/projets/"+strconv.FormatInt(p.ID, 10), http.StatusSeeOther)
}

// mergeMethod règle la méthode de fusion des PR d'un projet.
func (s *server) mergeMethod(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	method := r.FormValue("methode")
	if !slices.Contains(store.MergeMethods, method) {
		s.renderBoard(w, http.StatusUnprocessableEntity, p, "Méthode de fusion inconnue : squash, merge ou rebase.", ticketForm{})
		return
	}
	if err := s.d.Engine.SetMergeMethod(p.ID, method); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.renderBoard(w, http.StatusUnprocessableEntity, p, err.Error(), ticketForm{})
		return
	}
	http.Redirect(w, r, "/projets/"+strconv.FormatInt(p.ID, 10), http.StatusSeeOther)
}

// redoLaunchSheet demande à l'Éclaireur de réécrire la fiche de lancement du projet.
func (s *server) redoLaunchSheet(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err := s.d.Engine.RedoLaunchSheet(p.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.renderBoard(w, http.StatusUnprocessableEntity, p, err.Error(), ticketForm{})
		return
	}
	http.Redirect(w, r, "/projets/"+strconv.FormatInt(p.ID, 10), http.StatusSeeOther)
}
