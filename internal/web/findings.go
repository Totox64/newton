package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"newton/internal/engine"
	"newton/internal/store"
	"newton/internal/workflow"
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
	Open           bool   // without ticket, not dismissed and not treated here: something is left to decide
	Pick           bool   // it may be chosen for a batch of tickets
	Treatable      bool   // it may still be fixed in this ticket
	SendsBack      bool   // fixing it here would send the ticket to the Developer at once: to be confirmed
	Unconfirmed    bool   // clicked without that confirmation: shown again with it open
	Waiting        string // when the Developer will get a defect treated here
	Path, PartPath string // address a new ticket is sent to; address of the part which reported it
	DismissPath    string // address which sets the defect aside or restores it
	TreatPath      string // address which has it fixed in this ticket
	UnlinkPath     string // address which says the existing ticket is about something else
	DevPath        string // address of the Development part
	Tab            string // tab the forms of the actions come back to
	FromBoard      bool   // the sheet was opened from the board: its forms say so
}

// findingsView is the block of the defects reported outside the ticket.
type findingsView struct {
	Items   []findingView
	Summary string       // counts of the heading
	AllDone bool         // nothing left to decide
	Hint    string       // what « Traiter ici » does, "" when no defect offers it
	Result  *batchResult // what became of the last batch, nil if the address names none
	// Batch: at least two defects are left to decide, whose tickets may be created in one go, at BatchPath.
	Batch     bool
	BatchPath string
	// LastChance warns, before a recette is validated, that « Traiter ici » will be gone afterwards.
	LastChance string
}

// inboxOrigin is the value of the "de" parameter of the addresses of the actions sent from the inbox. It is in the
// address and not in a field: nothing of an oversized request can be read.
const inboxOrigin = "a-traiter"

// findings builds the block of a sheet, nil when the ticket has reported nothing. unconfirmed is the defect whose
// confirmation is to be shown open, 0 if none; lot is the result of a batch, as the address gives it.
func (s *server) findings(t store.Ticket, passes map[string][]store.Pass, tab string, fromBoard bool,
	unconfirmed int64, lot string) (*findingsView, error) {
	found, err := s.d.Store.Findings(t.ID)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	titles := map[string]string{}
	for _, p := range sheetParts {
		titles[p.key] = p.title
	}
	v := &findingsView{}
	var open, dismissed, here int
	origin := ""
	if fromBoard {
		origin = "&de=" + boardOrigin
	}
	for _, f := range found {
		item := findingView{Finding: f, PartTitle: titles[f.Part],
			Path:        findingPath(t.ID, f.ID) + "/ticket",
			DismissPath: findingPath(t.ID, f.ID) + "/ecarter",
			TreatPath:   findingPath(t.ID, f.ID) + "/ici",
			UnlinkPath:  findingPath(t.ID, f.ID) + "/rapprochement",
			PartPath:    ticketPath(t.ID) + "?partie=" + f.Part + origin,
			DevPath:     ticketPath(t.ID) + "?partie=developpement" + origin,
			Waiting:     waitingSentence(t),
			Tab:         tab, FromBoard: fromBoard}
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
		case f.Here:
			here++
		case !item.ShowMatch && (item.Ticket == nil || item.Ticket.Archived):
			item.Open = true
			item.Treatable = workflow.CanTreatFinding(t)
			item.SendsBack = item.Treatable && workflow.TreatSendsBack(t)
			item.Unconfirmed = item.SendsBack && f.ID == unconfirmed
			open++
		}
		if item.Treatable {
			v.Hint = treatHint(t)
		}
		v.Items = append(v.Items, item)
	}
	if open > 1 {
		v.Batch, v.BatchPath = true, ticketPath(t.ID)+"/defauts/tickets"
		for i := range v.Items {
			v.Items[i].Pick = v.Items[i].Open
		}
	}
	v.Summary, v.AllDone = findingsSummary(len(found), open, dismissed, here), open == 0
	if v.Result, err = s.batchResult(lot, found); err != nil {
		return nil, err
	}
	return v, nil
}

// openFindings is the block of the inbox: the defects of t still to decide, shown before the validation named by kind.
// It is nil for any other kind of item, and when nothing is left to decide. unconfirmed is as for findings.
//
// A validation is one of the stops of the specification, or the recette.
func (s *server) openFindings(t store.Ticket, kind string, unconfirmed int64) (*findingsView, error) {
	if !isValidation(kind) {
		return nil, nil
	}
	passes, err := s.d.Store.Passes(t.ID)
	if err != nil {
		return nil, err
	}
	v, err := s.findings(t, passes, "", false, unconfirmed, "")
	if err != nil || v == nil {
		return nil, err
	}
	var open []findingView
	for _, item := range v.Items {
		if !item.Open {
			continue
		}
		for _, path := range []*string{&item.Path, &item.DismissPath, &item.TreatPath} {
			*path += "?de=" + inboxOrigin
		}
		open = append(open, item)
	}
	if len(open) == 0 {
		return nil, nil
	}
	v.Items, v.Summary = open, fmt.Sprintf("%d à décider", len(open))
	if kind == "recette" {
		v.LastChance = "Après la validation de la recette, «\u00a0Traiter ici\u00a0» ne sera plus possible."
	}
	return v, nil
}

// isValidation tells whether an item of this kind is validated: a stop of the specification or the recette.
func isValidation(kind string) bool {
	_, stop := gates[kind]
	return stop || kind == "recette"
}

// treatHint says what « Traiter ici » does before the click: it cannot be undone.
func treatHint(t store.Ticket) string {
	if workflow.TreatSendsBack(t) {
		return "« Traiter ici » renvoie tout de suite ce ticket au Développeur, puis il repasse par la revue et la recette. Ce choix ne s'annule pas."
	}
	return "« Traiter ici » ajoute la correction du défaut à ce ticket, sans interrompre l'agent en cours. Ce choix ne s'annule pas."
}

// waitingSentence says when the Developer will get a defect treated here which no run received yet.
func waitingSentence(t store.Ticket) string {
	switch {
	case t.Step == "backlog", t.Step == "specification":
		return "Le Développeur le corrigera en plus de la spec."
	case t.State == "running":
		return "Le ticket ira au Développeur dès que l'exécution en cours sera finie."
	case t.Paused, t.State == "failed", t.State == "question", t.State == "cifiles":
		return "Le Développeur le recevra quand le ticket repartira."
	}
	return "Le Développeur le recevra à son prochain passage."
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

// sentSheet is the address of the sheet, on the tab and with the origin the action was sent from, with the extra
// parameters given.
func sentSheet(r *http.Request, ticketID int64, extra ...string) string {
	var query []string
	if part := sentPart(r); part != "" {
		query = append(query, "partie="+part)
	}
	if fromBoard(r) {
		query = append(query, "de="+boardOrigin)
	}
	query = append(query, extra...)
	to := ticketPath(ticketID)
	if len(query) > 0 {
		to += "?" + strings.Join(query, "&")
	}
	return to
}

// backToFinding is the address of the sheet an action was sent from, at the defect.
func backToFinding(r *http.Request, ticketID, findingID int64) string {
	return fmt.Sprintf("%s#defaut-%d", sentSheet(r, ticketID), findingID)
}

// fromInbox tells whether an action on a defect was sent from the inbox.
func fromInbox(r *http.Request) bool { return r.URL.Query().Get("de") == inboxOrigin }

// afterFinding redirects after an accepted action on a defect: to the sheet, or to the inbox item it was sent from. A
// ticket which waits for nothing any more has left the inbox: the first remaining item is shown, from the top.
func (s *server) afterFinding(w http.ResponseWriter, r *http.Request, ticketID, findingID int64) {
	to := backToFinding(r, ticketID, findingID)
	if fromInbox(r) {
		t, err := s.d.Store.Ticket(ticketID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		to = "/a-traiter"
		if pendingKind(t) != "" {
			to = fmt.Sprintf("/a-traiter?ticket=%d#decision", ticketID)
		}
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// refuseFinding shows why an action on a defect of t was refused, on the screen it was sent from.
func (s *server) refuseFinding(w http.ResponseWriter, r *http.Request, t store.Ticket, msg string) {
	if fromInbox(r) {
		s.renderInbox(w, http.StatusUnprocessableEntity, inboxState{Ticket: t.ID, Error: msg})
		return
	}
	s.renderTicket(w, http.StatusUnprocessableEntity, t,
		sheetState{Part: sentPart(r), Error: msg, FromBoard: fromBoard(r)})
}

// cancelledInInbox is the cancelled ticket of a defect acted on from the inbox: such a late click gets a message there,
// where the sheet answers that it does not exist.
func (s *server) cancelledInInbox(r *http.Request) (store.Ticket, bool) {
	id, ok := pathID(r)
	if !ok || !fromInbox(r) {
		return store.Ticket{}, false
	}
	t, err := s.d.Store.Ticket(id)
	if err != nil || !t.Archived {
		return store.Ticket{}, false
	}
	f, err := s.d.Store.Finding(findingID(r))
	return t, err == nil && f.TicketID == t.ID
}

// dismissFinding sets a defect aside or restores it. The ticket is left as it is: the engine is not concerned.
func (s *server) dismissFinding(w http.ResponseWriter, r *http.Request) {
	t, ok := s.loadTicket(r)
	if !ok {
		if t, ok = s.cancelledInInbox(r); ok {
			s.refuseFinding(w, r, t, "Ce ticket est annulé : le défaut ne peut plus être écarté.")
			return
		}
		http.NotFound(w, r)
		return
	}
	refuse := func(msg string) { s.refuseFinding(w, r, t, msg) }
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
	case errors.Is(err, store.ErrFindingHere):
		refuse("Ce défaut est déjà traité dans ce ticket : il ne peut pas être écarté.")
	case err != nil:
		refuse(err.Error())
	default:
		s.afterFinding(w, r, t.ID, id)
	}
}

// treatFinding has a defect fixed in the ticket which reported it. The ticket is read even cancelled: a late click
// gets a message.
func (s *server) treatFinding(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := s.d.Store.Finding(findingID(r))
	if errors.Is(err, store.ErrNotFound) || (err == nil && f.TicketID != id) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	refusal := s.d.Engine.TreatFinding(id, f.ID, r.PostFormValue("confirme") == "1")
	if refusal == nil {
		s.afterFinding(w, r, id, f.ID)
		return
	}
	// Read again: the ticket may have moved since the page was shown.
	t, err := s.d.Store.Ticket(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !errors.Is(refusal, engine.ErrTreatUnconfirmed) {
		s.refuseFinding(w, r, t, treatRefusal(t, refusal))
		return
	}
	s.askConfirmation(w, r, t, f.ID)
}

// askConfirmation answers a single click which would have sent t to the Developer at once: the screen it was sent from
// comes back with the confirmation of the defect open.
func (s *server) askConfirmation(w http.ResponseWriter, r *http.Request, t store.Ticket, findingID int64) {
	// The inbox offers it only on the item of a validation.
	if kind := pendingKind(t); fromInbox(r) && (t.Archived || !isValidation(kind)) {
		s.refuseFinding(w, r, t, fmt.Sprintf("Le ticket #%d a changé d'état depuis l'affichage. Rien n'a été envoyé : une confirmation est maintenant nécessaire, ouvre sa fiche pour traiter ce défaut ici.", t.ID))
		return
	}
	if !workflow.TreatSendsBack(t) { // moved again since the refusal: there is no confirmation to put the message in
		where := " de cette fiche"
		if fromInbox(r) {
			where = ""
		}
		s.refuseFinding(w, r, t, "Le ticket a changé d'état depuis l'affichage"+where+". Rien n'a été envoyé : clique de nouveau sur « Traiter ici ».")
		return
	}
	if fromInbox(r) {
		s.renderInbox(w, http.StatusUnprocessableEntity, inboxState{Ticket: t.ID, Unconfirmed: findingID})
		return
	}
	s.renderTicket(w, http.StatusUnprocessableEntity, t,
		sheetState{Part: sentPart(r), FromBoard: fromBoard(r), Unconfirmed: findingID})
}

// treatRefusal words why a defect of t cannot be fixed in it.
func treatRefusal(t store.Ticket, err error) string {
	switch {
	case errors.Is(err, store.ErrFindingDismissed):
		return "Ce défaut a été écarté : rétablis-le pour le traiter ici."
	case errors.Is(err, store.ErrFindingTaken):
		return "Ce défaut a déjà un ticket : il ne peut pas être traité ici."
	case errors.Is(err, store.ErrFindingHere):
		return "Ce défaut est déjà à traiter dans ce ticket."
	case !errors.Is(err, engine.ErrTreatRefused):
		return err.Error()
	case t.Archived:
		return "Ce ticket est annulé : le défaut ne peut plus y être traité."
	case t.Step == "termine":
		return "Ce ticket est terminé : le défaut ne peut plus y être traité. Crée un ticket."
	}
	return "Ce ticket est déjà en intégration : le défaut ne peut plus y être traité. Crée un ticket."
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
		if t, ok = s.cancelledInInbox(r); ok {
			s.refuseFinding(w, r, t, "Ce ticket est annulé : aucun ticket n'a été créé.")
			return
		}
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
		case errors.Is(err, store.ErrFindingHere):
			err = errors.New("Ce défaut est déjà traité dans ce ticket : aucun ticket n'a été créé.")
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
		refused := &refusedDefect{Finding: now, Form: form}
		if fromInbox(r) {
			s.renderInbox(w, http.StatusUnprocessableEntity, inboxState{Ticket: t.ID, Refused: refused})
			return
		}
		s.renderTicket(w, http.StatusUnprocessableEntity, t,
			sheetState{Part: sentPart(r), FromBoard: fromBoard(r), Refused: refused})
	}
	if _, ok := s.newTicket(w, r, create, refused); ok {
		s.afterFinding(w, r, t.ID, f.ID)
	}
}

// findingsSummary words the counts of the heading: every defect, then those without a ticket, those treated here and
// those set aside. With a defect treated here, nothing says that they all have a ticket.
func findingsSummary(total, open, dismissed, here int) string {
	out := plural(total, "signalé", "signalés")
	switch {
	case open > 0:
		out += fmt.Sprintf(" · %d sans ticket", open)
	case here > 0:
	case dismissed > 0:
		out += " · rien à traiter"
	case total == 1:
		return out + " · il a un ticket"
	default:
		return out + " · tous ont un ticket"
	}
	if here > 0 {
		out += " · " + plural(here, "traité ici", "traités ici")
	}
	if dismissed > 0 {
		out += " · " + plural(dismissed, "écarté", "écartés")
	}
	return out
}
