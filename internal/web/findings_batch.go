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

// batchResult is what became of the defects of a batch, shown at the top of the block.
type batchResult struct {
	Created        []batchEntry
	Missed         []batchEntry
	CreatedHeading string
	MissedHeading  string
	Lot            string // the « lot » parameter, holding only what was kept of the one asked for
}

// batchEntry is one defect of a batch.
type batchEntry struct {
	Title  string        // of the defect
	Reason string        // why it gave no ticket, "" when it did
	Ticket *store.Ticket // the ticket it has, cancelled or not; nil if none is named
}

// batchResult reads the « lot » parameter of a sheet. An entry which is malformed, of an unknown code or about a defect
// of another ticket is ignored; nil when none is left.
func (s *server) batchResult(lot string, found []store.Finding) (*batchResult, error) {
	codes := map[int64]string{}
	for _, part := range strings.Split(lot, ".") {
		name, code, _ := strings.Cut(part, "-")
		if id, err := strconv.ParseInt(name, 10, 64); err == nil && codes[id] == "" {
			codes[id] = code
		}
	}
	res := &batchResult{}
	var kept []string
	for _, f := range found {
		entry := batchEntry{Title: f.Title}
		var id int64 // the ticket to name
		var err error
		code := codes[f.ID]
		switch code {
		case lotCreated:
			if f.Created == 0 {
				continue
			}
			id = f.Created
		case lotDismissed:
			entry.Reason = "écarté entre-temps"
		case lotHere:
			entry.Reason = "déjà traité dans ce ticket"
		case lotTaken:
			entry.Reason = "a déjà un ticket"
			if id, err = s.takenBy(f); err != nil {
				return nil, err
			}
		default:
			continue
		}
		if id != 0 {
			t, err := s.d.Store.Ticket(id)
			if err != nil {
				return nil, err
			}
			entry.Ticket = &t
		}
		kept = append(kept, fmt.Sprintf("%d-%s", f.ID, code))
		if code == lotCreated {
			res.Created = append(res.Created, entry)
		} else {
			res.Missed = append(res.Missed, entry)
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	res.Lot = strings.Join(kept, ".")
	res.CreatedHeading = plural(len(res.Created), "ticket créé", "tickets créés")
	res.MissedHeading = "Aucun ticket créé"
	if len(res.Created) > 0 {
		res.MissedHeading = plural(len(res.Missed), "défaut n'a pas donné de ticket", "défauts n'ont pas donné de ticket")
	}
	return res, nil
}

// takenBy is the ticket which makes a defect taken: the existing one the agent named or the one created from it,
// preferably one which is not cancelled; 0 if the defect names none.
func (s *server) takenBy(f store.Finding) (int64, error) {
	for _, id := range []int64{f.Existing, f.Created} {
		if id == 0 {
			continue
		}
		t, err := s.d.Store.Ticket(id)
		if err != nil {
			return 0, err
		}
		if !t.Archived {
			return id, nil
		}
	}
	if f.Created != 0 {
		return f.Created, nil
	}
	return f.Existing, nil
}
