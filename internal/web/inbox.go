package web

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"newton/internal/store"
)

// actionView est ce dont un bloc d'action a besoin.
type actionView struct {
	Ticket    store.Ticket
	Kind      string // ce que le ticket attend : "question", "spec", "recette", "arrete" ou rien
	Question  *store.Question
	HasDesign bool
	Retour    string // page où revenir après l'action ; vide = la fiche du ticket
}

// actionFor prépare le bloc d'action d'un ticket.
func (s *server) actionFor(t store.Ticket, sections map[string]string, retour string) actionView {
	v := actionView{Ticket: t, Kind: pendingKind(t), HasDesign: sections["design"] != "", Retour: retour}
	if v.Kind == "question" {
		if q, open, _ := s.d.Store.OpenQuestion(t.ID); open {
			v.Question = &q
		}
	}
	return v
}

// localPath décrit les adresses de pages de Newton : un chemin fait de caractères ordinaires.
// Tout le reste est refusé, notamment les caractères que le navigateur retire avant de lire l'adresse.
var localPath = regexp.MustCompile(`^/[A-Za-z0-9/_?=&.%-]*$`)

// safeReturn rend l'adresse de retour si elle désigne une page de Newton, sinon rien.
func safeReturn(v string) string {
	if !localPath.MatchString(v) || strings.HasPrefix(v, "//") {
		return ""
	}
	return v
}

type inboxData struct {
	chrome
	Items    []pendingItem
	Selected *pendingItem
	Body     string // partie de fiche à lire avant de décider, en Markdown
	Action   actionView
}

// inbox affiche ce qui bloque sur l'utilisateur : la liste, et le détail d'un élément.
func (s *server) inbox(w http.ResponseWriter, r *http.Request) {
	frame, items, err := s.frame("À traiter", "a-traiter", "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := inboxData{chrome: frame, Items: items}
	data.Path = "/a-traiter"
	data.usage(store.ScreenATraiter, "", 0, 0)
	if len(items) > 0 {
		// Le ticket demandé peut ne plus rien attendre : on montre alors le premier.
		selected := items[0]
		if id, err := strconv.ParseInt(r.URL.Query().Get("ticket"), 10, 64); err == nil {
			for _, it := range items {
				if it.Ticket.ID == id {
					selected = it
				}
			}
		}
		sections, err := s.d.Store.Sections(selected.Ticket.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		data.Selected = &selected
		// La page se met à jour sur l'élément affiché : il ne change pas sous les yeux quand un autre arrive en tête.
		data.Path = "/a-traiter?ticket=" + strconv.FormatInt(selected.Ticket.ID, 10)
		data.usage(store.ScreenATraiter, "", selected.Ticket.ProjectID, selected.Ticket.ID)
		data.Body = sections[selected.Kind] // "spec" et "recette" sont aussi des noms de partie
		data.Action = s.actionFor(selected.Ticket, sections, "/a-traiter")
	}
	s.render(w, http.StatusOK, "a-traiter", data)
}
