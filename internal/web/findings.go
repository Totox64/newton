package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"newton/internal/store"
)

// findingView is one defect of the block of the sheet.
type findingView struct {
	store.Finding
	PartTitle      string
	ShownPass      int           // 0 when the part has a single pass
	Ticket         *store.Ticket // latest ticket created from the defect, cancelled or not; nil if none
	Status, Class  string        // where this ticket stands, when it is not cancelled
	Match          *store.Ticket // existing ticket named by the agent, cancelled or not; nil if none
	MatchStatus    string        // where it stands, when it is not cancelled
	MatchClass     string
	ShowMatch      bool   // the existing ticket is not cancelled: it takes the place of everything else
	Open           bool   // without ticket and not dismissed: it may be created
	Path, PartPath string // address a new ticket is sent to; address of the part which reported it
	DismissPath    string // address which sets the defect aside or restores it
	UnlinkPath     string // address which says the existing ticket is about something else
}

// findingsView is the block of the defects reported outside the ticket.
type findingsView struct {
	Items   []findingView
	Summary string // counts of the heading
	AllDone bool   // nothing left to decide
}

// findings builds the block of a sheet, nil when the ticket has reported nothing.
func (s *server) findings(t store.Ticket, passes map[string][]store.Pass, fromBoard bool) (*findingsView, error) {
	found, err := s.d.Store.Findings(t.ID)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	titles := map[string]string{}
	for _, p := range sheetParts {
		titles[p.key] = p.title
	}
	v := &findingsView{}
	var open, dismissed int
	origin := ""
	if fromBoard {
		origin = "&de=" + boardOrigin
	}
	for _, f := range found {
		item := findingView{Finding: f, PartTitle: titles[f.Part],
			Path:        findingPath(t.ID, f.ID) + "/ticket",
			DismissPath: findingPath(t.ID, f.ID) + "/ecarter",
			UnlinkPath:  findingPath(t.ID, f.ID) + "/rapprochement",
			PartPath:    ticketPath(t.ID) + "?partie=" + f.Part + origin}
		if len(passes[f.Part]) > 1 {
			item.ShownPass = f.Pass
		}
		if f.Created != 0 {
			created, err := s.d.Store.Ticket(f.Created)
			if err != nil {
				return nil, err
			}
			item.Ticket = &created
			item.Status = ticketStatus(created)
			_, item.Class = cardState(created, waitView{})
		}
		if f.Existing != 0 {
			match, err := s.d.Store.Ticket(f.Existing)
			if err != nil {
				return nil, err
			}
			item.Match = &match
			if !match.Archived {
				item.ShowMatch = true
				item.MatchStatus = ticketStatus(match)
				_, item.MatchClass = cardState(match, waitView{})
			}
		}
		switch {
		case f.Dismissed:
			dismissed++
		case !item.ShowMatch && (item.Ticket == nil || item.Ticket.Archived):
			item.Open = true
			open++
		}
		v.Items = append(v.Items, item)
	}
	v.Summary, v.AllDone = findingsSummary(len(found), open, dismissed), open == 0
	return v, nil
}

// findingPath is the address the actions on a defect are sent under.
func findingPath(ticketID, findingID int64) string {
	return fmt.Sprintf("%s/defauts/%d", ticketPath(ticketID), findingID)
}

// findingID is the defect named by the request, 0 if the name is not one.
func findingID(r *http.Request) int64 {
	id, err := strconv.ParseInt(r.PathValue("defaut"), 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// sentPart is the tab the form of an action on a defect was sent from, "" for the default one.
func sentPart(r *http.Request) string {
	if part := r.PostFormValue("partie"); usageParts[part] {
		return part
	}
	return ""
}

// backToFinding is the address of the sheet, on the tab and with the origin the action was sent from, at the defect.
func backToFinding(r *http.Request, ticketID, findingID int64) string {
	var query []string
	if part := sentPart(r); part != "" {
		query = append(query, "partie="+part)
	}
	if fromBoard(r) {
		query = append(query, "de="+boardOrigin)
	}
	to := ticketPath(ticketID)
	if len(query) > 0 {
		to += "?" + strings.Join(query, "&")
	}
	return fmt.Sprintf("%s#defaut-%d", to, findingID)
}

// dismissFinding sets a defect aside or restores it. The ticket is left as it is: the engine is not concerned.
func (s *server) dismissFinding(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	refuse := func(msg string) {
		s.renderTicket(w, http.StatusUnprocessableEntity, t,
			sheetState{Part: sentPart(r), Error: msg, FromBoard: fromBoard(r)})
	}
	on, valid := onOff(r.PostFormValue("on"))
	if !valid {
		refuse("Valeur invalide.")
		return
	}
	id := findingID(r)
	switch err := s.d.Store.SetFindingDismissed(t.ID, id, on); {
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, store.ErrFindingTaken):
		refuse("Ce défaut a déjà un ticket : il ne peut pas être écarté.")
	case err != nil:
		refuse(err.Error())
	default:
		http.Redirect(w, r, backToFinding(r, t.ID, id), http.StatusSeeOther)
	}
}

// unlinkFinding removes the existing ticket named for a defect: the user says it is about something else.
func (s *server) unlinkFinding(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	id := findingID(r)
	switch err := s.d.Store.UnlinkFinding(t.ID, id); {
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		http.Redirect(w, r, backToFinding(r, t.ID, id), http.StatusSeeOther)
	}
}

// refusedDefect is a « Nouveau ticket » window sent from a sheet and refused, to be shown again.
type refusedDefect struct {
	store.Finding
	Form ticketForm
}

// defectTicketWindow is the window of a sheet which has a block of defects, filled again after a refusal.
func (s *server) defectTicketWindow(p store.Project, t store.Ticket, tab string, fromBoard bool,
	refused *refusedDefect) (*newTicketWindow, error) {
	tickets, err := s.d.Store.TicketsByProject(p.ID)
	if err != nil {
		return nil, err
	}
	var form ticketForm
	if refused != nil {
		form = refused.Form
	}
	win := newWindow(p, tickets, form)
	win.Rows = 8
	win.Defect = &defectWindow{TicketID: t.ID, Tab: tab, FromBoard: fromBoard}
	if refused != nil {
		win.Action = findingPath(t.ID, refused.ID) + "/ticket"
		for _, part := range sheetParts {
			if part.key == refused.Part {
				win.Defect.PartTitle = part.title
			}
		}
		button := "creer"
		if refused.Dismissed {
			button = "retablir"
		}
		win.Defect.Opener = fmt.Sprintf("defaut-%d-%s", refused.ID, button)
	}
	return &win, nil
}

// ticketFromFinding creates a ticket from a defect, with the window of the sheet which reported it.
func (s *server) ticketFromFinding(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := s.d.Store.Finding(findingID(r))
	if errors.Is(err, store.ErrNotFound) || (err == nil && f.TicketID != t.ID) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	create := func(parent int64, prio bool, kind, title, description string, autonomous *bool) (store.Ticket, error) {
		created, err := s.d.Store.CreateTicketFromFinding(t.ProjectID, f.ID, parent, prio, kind, title, description, autonomous)
		switch {
		case errors.Is(err, store.ErrFindingDismissed):
			err = errors.New("Ce défaut a été écarté : rétablissez-le pour créer un ticket.")
		case errors.Is(err, store.ErrFindingTaken):
			err = errors.New("Ce défaut a déjà un ticket : aucun autre n'a été créé.")
		}
		return created, err
	}
	refused := func(form ticketForm) {
		// Read again: the defect may have been set aside since the page was shown.
		now, err := s.d.Store.Finding(f.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.renderTicket(w, http.StatusUnprocessableEntity, t, sheetState{Part: sentPart(r), FromBoard: fromBoard(r),
			Refused: &refusedDefect{Finding: now, Form: form}})
	}
	if _, ok := s.newTicket(w, r, create, refused); ok {
		http.Redirect(w, r, backToFinding(r, t.ID, f.ID), http.StatusSeeOther)
	}
}

// findingsSummary words the counts of the heading: every defect, then those without a ticket and those set aside.
func findingsSummary(total, open, dismissed int) string {
	out := plural(total, "signalé", "signalés")
	switch {
	case open > 0:
		out += fmt.Sprintf(" · %d sans ticket", open)
	case dismissed > 0:
		out += " · rien à traiter"
	case total == 1:
		return out + " · il a un ticket"
	default:
		return out + " · tous ont un ticket"
	}
	if dismissed > 0 {
		out += " · " + plural(dismissed, "écarté", "écartés")
	}
	return out
}
