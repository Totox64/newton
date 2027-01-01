package web

import (
	"net/http"
	"strconv"

	"newton/internal/store"
)

// A sheet opened from the board of its project carries that origin in its address (?de=kanban) and in its forms.

// An accepted decision taken on such a sheet goes back to the board, which names it from the key in its address.
// The creation of a ticket, made on the board, is confirmed the same way.

// decisionLabels is what the board says of each decision, or of a creation; its keys are the only ones it accepts.
var decisionLabels = map[string]string{
	"valider-maquette":      "Maquette validée",
	"valider-architecture":  "Architecture validée",
	"valider-spec":          "Spécification validée",
	"valider-recette":       "Recette validée",
	"repondre":              "Réponse envoyée",
	"repondre-plusieurs":    "Réponses envoyées",
	"relancer":              "Ticket relancé",
	"modifier-spec":         "Modification demandée : Spec",
	"modifier-design":       "Modification demandée : Design",
	"modifier-architecture": "Modification demandée : Architecture",
	"renvoyer":              "Renvoyé au développement",
	"autoriser-ci":          "Changements de CI autorisés",
	"valider-proposition":   "Proposition validée, envoyée au Backlog",
	"creer":                 "Ticket créé",
}

// confirmation is the box of the board that follows a decision or a creation.
type confirmation struct {
	Label  string
	Ticket store.Ticket
}

// confirmationOf reads the confirmation asked for by the address of the board of p, nil if there is none to show.
func (s *server) confirmationOf(r *http.Request, p store.Project) *confirmation {
	q := r.URL.Query()
	label, known := decisionLabels[q.Get("fait")]
	id, err := strconv.ParseInt(q.Get("ticket"), 10, 64)
	if !known || err != nil {
		return nil
	}
	t, err := s.d.Store.Ticket(id)
	if err != nil || t.Archived || t.ProjectID != p.ID {
		return nil
	}
	return &confirmation{Label: label, Ticket: t}
}

// boardOrigin is the only origin a sheet knows.
const boardOrigin = "kanban"

// fromBoard tells whether the form of an action comes from a sheet opened from the board.
func fromBoard(r *http.Request) bool { return r.PostFormValue("de") == boardOrigin }

// boardSheetPath is the address of a sheet opened from the board, or the plain one.
func boardSheetPath(id int64, fromBoard bool) string {
	if fromBoard {
		return ticketPath(id) + "?de=" + boardOrigin
	}
	return ticketPath(id)
}

// boardDonePath is the address of the board that confirms what key names, done on the ticket.
func boardDonePath(t store.Ticket, key string) string {
	return "/projets/" + strconv.FormatInt(t.ProjectID, 10) + "?fait=" + key + "&ticket=" + strconv.FormatInt(t.ID, 10)
}

// validationKey names the validation of a ticket, read before it: what it validates depends on its step.
func validationKey(t store.Ticket) string {
	if t.Step == "recette" {
		return "valider-recette"
	}
	return "valider-" + stopKind(t)
}

// decided is the key of a decision that does not depend on the ticket.
func decided(key string) func(store.Ticket) string {
	return func(store.Ticket) string { return key }
}
