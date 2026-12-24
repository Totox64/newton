package web

import (
	"net/http"
	"strconv"

	"newton/internal/store"
)

// A sheet opened from the board of its project carries that origin in its address (?de=kanban) and in its forms.

// An accepted decision taken on such a sheet goes back to the board, which names it from the key in its address.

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

// boardDonePath is the address of the board that confirms the decision key, taken on the ticket.
func boardDonePath(t store.Ticket, key string) string {
	return "/projets/" + strconv.FormatInt(t.ProjectID, 10) + "?fait=" + key + "&ticket=" + strconv.FormatInt(t.ID, 10)
}

// validationKey names the validation of a ticket, read before it: what it validates depends on its step.
func validationKey(t store.Ticket) string {
	if t.Step == "recette" {
		return "valider-recette"
	}
	return "valider-spec"
}

// decided is the key of a decision that does not depend on the ticket.
func decided(key string) func(store.Ticket) string {
	return func(store.Ticket) string { return key }
}
