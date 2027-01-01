package web

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"newton/internal/store"
)

// actionView est ce dont un bloc d'action a besoin.
type actionView struct {
	Ticket    store.Ticket
	Kind      string           // ce que le ticket attend : "question", "maquette", "architecture", "spec", "recette", "arrete" ou rien
	Questions []store.Question // pending questions, in the order the agent asked them
	HasDesign bool
	Retour    string // page où revenir après l'action ; vide = la fiche du ticket
	FromBoard bool   // the sheet was opened from the board: its forms say so
	Typed     typedText
}

// actionFor prépare le bloc d'action d'un ticket.
func (s *server) actionFor(t store.Ticket, sections map[string]string, retour string) actionView {
	v := actionView{Ticket: t, Kind: pendingKind(t), HasDesign: sections["design"] != "", Retour: retour}
	if v.Kind == "question" {
		v.Questions, _ = s.d.Store.OpenQuestions(t.ID)
	}
	return v
}

// Goto returns the link to the action block, or nil when no block is shown: the link and the block's anchor both
// depend on it, so that one never exists without the other.
func (v actionView) Goto() *gotoLink {
	link, ok := gotoLinks[v.Kind]
	if !ok || (v.Kind == "question" && len(v.Questions) == 0) {
		return nil
	}
	if n := v.Ticket.OpenQuestions; v.Kind == "question" && n > 1 {
		link.Label = "À toi : répondre aux " + severalQuestions(n)
	}
	link.TicketID = v.Ticket.ID
	return &link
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
	Read     inboxRead
	Action   actionView
	Audit    *inboxAudit // détail d'un audit arrêté
}

// inboxRead is what is read before deciding. Ticket, Mockups, Files, Shots, OtherShots, Verdict and VerdictOK have
// the same names as in ticketData: the blocks shared with the ticket page accept both.
type inboxRead struct {
	Ticket  store.Ticket
	Parts   []inboxPart // the folds of a stop of the specification step
	Content string      // the text of an acceptance report to approve, in Markdown
	Mockups []mockup
	Files   []string
	Shots   []string
	// OtherShots are the captures the recette does not cite, folded below Shots.
	OtherShots []string
	Pieces     pieceSet // pieces the names written in those texts link to
	Verdict    string
	VerdictOK  bool
}

// PieceCount is the number of mockups and files shown with the design.
func (v inboxRead) PieceCount() int { return len(v.Mockups) + len(v.Files) }

// inboxPart est une partie de la fiche lue à un arrêt de la spécification.
type inboxPart struct {
	Key, Title, Content string
	Open                bool // what the stop validates is shown unfolded
}

// read rassemble ce que le bouton de décision du ticket engage.
func (s *server) read(t store.Ticket, kind string, sections map[string]string) (inboxRead, error) {
	v := inboxRead{Ticket: t}
	switch kind {
	case "maquette", "architecture", "spec":
		for _, p := range sheetParts {
			if gates[kind].Reads[p.key] && sections[p.key] != "" {
				v.Parts = append(v.Parts, inboxPart{Key: p.key, Title: p.title, Content: sections[p.key], Open: gates[kind].Open[p.key]})
			}
		}
		files, shots := s.pieces(t.ID)
		v.Pieces = newPieceSet(t.ID, files, shots)
		if sections["design"] != "" {
			v.Mockups, v.Files = s.splitMockups(t.ID, files)
		}
	case "recette":
		v.Content = sections["recette"]
		files, shots := s.pieces(t.ID)
		v.Pieces = newPieceSet(t.ID, files, shots)
		v.Shots, v.OtherShots = splitShots(v.Content, shots)
		if v.Content != "" {
			last, err := s.d.Store.LastVerdict(t.ID, "testeur")
			if err != nil {
				return v, err
			}
			v.Verdict, v.VerdictOK = verdict(last)
		}
	}
	return v, nil
}

// inboxAudit est le détail d'un audit arrêté.
type inboxAudit struct {
	Passes       []passChip
	Pass, Origin string // Pass: name of the failed pass
	Selection    bool   // the failed step is the selection
	// SelectionOnly: a selection on the reserve alone, not an audit.
	SelectionOnly bool
	Started       time.Time
	Created       int // proposals already created, by an audit open during the update
	Found         int // candidates found by this audit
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
		// L'élément demandé peut ne plus rien attendre : on montre alors le premier.
		selected := items[0]
		q := r.URL.Query()
		for _, it := range items {
			if (it.Audit != nil && q.Get("audit") == strconv.FormatInt(it.Audit.ID, 10)) ||
				(it.Audit == nil && q.Get("ticket") == strconv.FormatInt(it.Ticket.ID, 10)) {
				selected = it
			}
		}
		data.Selected = &selected
		// La page se met à jour sur l'élément affiché : il ne change pas sous les yeux quand un autre arrive en tête.
		data.Path = selected.URL()
		if a := selected.Audit; a != nil {
			data.usage(store.ScreenATraiter, "", a.ProjectID, 0)
			origin := "à la demande"
			if a.Auto {
				origin = "automatiquement"
			}
			found, _, err := s.d.Store.CandidateCounts(a.ID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			data.Audit = &inboxAudit{Passes: passChips(*a), Pass: store.PassName(a.Pass), Selection: a.Pass == store.PassSelection,
				SelectionOnly: a.SelectionOnly,
				Origin:        origin, Started: a.StartedAt, Created: a.Created, Found: found}
		} else {
			sections, err := s.d.Store.Sections(selected.Ticket.ID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			data.usage(store.ScreenATraiter, "", selected.Ticket.ProjectID, selected.Ticket.ID)
			if data.Read, err = s.read(selected.Ticket, selected.Kind, sections); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			data.Action = s.actionFor(selected.Ticket, sections, "/a-traiter")
		}
	}
	s.render(w, http.StatusOK, "a-traiter", data)
}
