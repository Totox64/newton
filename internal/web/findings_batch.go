package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"newton/internal/store"
)

// Codes of the « lot » parameter: what became of each defect of a batch.
const (
	lotCreated   = "cree"
	lotDismissed = "ecarte"
	lotHere      = "ici"
	lotTaken     = "pris"
)

// ticketsFromFindings creates one ticket per defect chosen in the block of a sheet, with the values the « Nouveau
// ticket » window proposes. Each creation checks its defect again: one which got a decision meanwhile is left out
// without holding the others back. The result travels in the address the sheet is read again at.
func (s *server) ticketsFromFindings(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	show := func(status int, msg string) {
		s.renderTicket(w, status, t, sheetState{Part: sentPart(r), Error: msg, FromBoard: fromBoard(r)})
	}
	if err := r.ParseForm(); err != nil {
		show(http.StatusUnprocessableEntity, "Envoi illisible.")
		return
	}
	found, err := s.d.Store.Findings(t.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	own := map[int64]bool{}
	for _, f := range found {
		own[f.ID] = true
	}
	// Every name is checked before anything is created.
	picked := map[int64]bool{}
	for _, v := range r.PostForm["defaut"] {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || !own[id] {
			http.NotFound(w, r)
			return
		}
		picked[id] = true
	}
	if len(picked) == 0 {
		show(http.StatusUnprocessableEntity, "Choisis au moins un défaut.")
		return
	}
	var outcome []string
	created := 0
	wake := func() {
		if created > 0 {
			s.d.Engine.Wake()
		}
	}
	for _, f := range found {
		if !picked[f.ID] {
			continue
		}
		code := lotCreated
		_, err := s.d.Store.CreateTicketFromFinding(t.ProjectID, f.ID, 0, false, "bug", f.Title, f.Description, nil)
		switch {
		case errors.Is(err, store.ErrFindingDismissed):
			code = lotDismissed
		case errors.Is(err, store.ErrFindingHere):
			code = lotHere
		case errors.Is(err, store.ErrFindingTaken):
			code = lotTaken
		case err != nil:
			wake()
			show(http.StatusInternalServerError, fmt.Sprintf("%s avant l'erreur : %v",
				plural(created, "ticket créé", "tickets créés"), err))
			return
		default:
			created++
		}
		outcome = append(outcome, fmt.Sprintf("%d-%s", f.ID, code))
	}
	wake()
	http.Redirect(w, r, sentSheet(r, t.ID, "lot="+strings.Join(outcome, "."))+"#defauts", http.StatusSeeOther)
}
