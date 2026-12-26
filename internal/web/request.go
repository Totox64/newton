package web

import (
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"newton/internal/engine"
	"newton/internal/store"
)

// editView is the « Modifier la demande » window of an editable ticket, filled with its current request.
type editView struct {
	Kind, Title, Description string
	Parent                   int64
	Parents                  []parentOption
	Pieces                   []currentPiece // attachments of the user; the Auditeur's capture is not one
	// Limits of the attachments, said in the window and read by its script.
	AttachLimits, AttachAccept, AttachExt string
	MaxFiles, MaxSize                     int
	Error                                 string // why the last save was refused: the window then opens again
}

// currentPiece is an attachment the ticket already has.
type currentPiece struct {
	Name, Size string
	Drop       bool // ticked for removal in the refused form
}

// editView builds the window of ticket t; parent is its parent ticket, nil if none.
func (s *server) editView(t store.Ticket, parent *store.Ticket) (*editView, error) {
	tickets, err := s.d.Store.TicketsByProject(t.ProjectID)
	if err != nil {
		return nil, err
	}
	v := &editView{Kind: t.Kind, Title: t.Title, Description: t.Description, Parent: t.Parent,
		Parents:      parentOptions(store.ParentCandidates(t, tickets)),
		AttachLimits: attachLimits(), AttachAccept: attachAccept(), AttachExt: strings.Join(attachExtList(), ","),
		MaxFiles: maxAttachments, MaxSize: maxAttachmentSize}
	// The current parent stays in the list even if it can no longer be chosen, so that saving keeps it.
	if parent != nil && !slices.ContainsFunc(v.Parents, func(o parentOption) bool { return o.ID == parent.ID }) {
		state := label(stepLabels, parent.Step)
		switch {
		case parent.Archived:
			state = "annulé"
		case parent.Step == "termine":
			state = "terminé"
		}
		v.Parents = append(v.Parents, newParentOption(*parent, state))
		sortParents(v.Parents)
	}
	dir := s.userPiecesDir(t.ID)
	for _, name := range engine.ListUserPieces(dir) {
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			v.Pieces = append(v.Pieces, currentPiece{Name: name, Size: fileSize(info.Size())})
		}
	}
	return v, nil
}

// refusedEdit is what was typed in a refused save.
type refusedEdit struct {
	Kind, Title, Description string
	Parent                   int64
	Drop                     []string // pieces ticked for removal
	Error                    string
}

// refill puts the input of a refused save back into the window.
func (v *editView) refill(f refusedEdit) {
	v.Kind, v.Title, v.Description, v.Error = f.Kind, f.Title, f.Description, f.Error
	// A parent absent from the list would be shown as « Aucun »: the current one stays then.
	if f.Parent == 0 || slices.ContainsFunc(v.Parents, func(o parentOption) bool { return o.ID == f.Parent }) {
		v.Parent = f.Parent
	}
	for i := range v.Pieces {
		v.Pieces[i].Drop = slices.Contains(f.Drop, v.Pieces[i].Name)
	}
}

// goneEdit is shown instead of the window when the ticket left during the input: what was typed stays readable.
type goneEdit struct {
	Title, Description string
	Files              bool // new files were chosen: they were not attached
}

const badEditParentMsg = "La demande n'a pas été modifiée : le ticket parent choisi n'est plus disponible (terminé, annulé, introuvable ou en attente de ce ticket). Choisis-en un autre ou « Aucun »."

// editRequest saves the new request of a ticket, all or nothing.
func (s *server) editRequest(w http.ResponseWriter, r *http.Request) {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	files, unreadable, done := readRequest(w, r)
	defer done()
	t, ok := s.loadTicket(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	typed := refusedEdit{Kind: r.FormValue("kind"), Title: strings.TrimSpace(r.FormValue("title")),
		Description: strings.TrimSpace(r.FormValue("description")), Drop: r.Form["retirer"]}
	parent, parentOK := parseParent(r.FormValue("parent"))
	typed.Parent = parent
	if !parentOK {
		typed.Parent = t.Parent
	}
	gone := func(t store.Ticket) {
		s.renderTicket(w, http.StatusUnprocessableEntity, t, sheetState{FromBoard: fromBoard(r),
			Gone: &goneEdit{Title: typed.Title, Description: typed.Description, Files: len(files) > 0}})
	}
	refuse := func(msg string) {
		if len(files) > 0 {
			msg += " Choisis de nouveau les fichiers à joindre."
		}
		typed.Error = msg
		s.renderTicket(w, http.StatusUnprocessableEntity, t, sheetState{FromBoard: fromBoard(r), Edit: &typed})
	}
	if !t.Editable() {
		gone(t)
		return
	}
	if unreadable != "" {
		// Nothing typed could be read: the window shows the current request again.
		typed = refusedEdit{Kind: t.Kind, Title: t.Title, Description: t.Description, Parent: t.Parent}
		refuse(unreadable + " Le formulaire reprend les valeurs actuelles du ticket.")
		return
	}

	dir := s.userPiecesDir(t.ID)
	current := engine.ListUserPieces(dir)
	kept := slices.DeleteFunc(slices.Clone(current), func(name string) bool { return slices.Contains(typed.Drop, name) })
	names, msg := checkAttachments(files, kept...)
	switch {
	case !validKind(typed.Kind):
		refuse(badKindMsg)
		return
	case textError(typed.Title, typed.Description) != "":
		refuse(textError(typed.Title, typed.Description))
		return
	case msg != "":
		refuse(msg)
		return
	case !parentOK:
		refuse(badEditParentMsg)
		return
	}

	// The new folder of pieces is prepared first; the transaction only renames. Untouched pieces stay as they are.
	var swap piecesSwap
	var apply func() error
	if len(files) > 0 || len(kept) != len(current) {
		stage, err := s.stagePieces(func(stage string) error {
			for _, name := range kept {
				if err := os.Link(filepath.Join(dir, name), filepath.Join(stage, name)); err != nil {
					return err
				}
			}
			return stageAttachments(files, names, stage)
		})
		if err != nil {
			refuse(unsavedFiles(err))
			return
		}
		defer os.RemoveAll(stage) // gone once swapped in
		swap = piecesSwap{dir: dir, stage: stage, aside: stage + "-ancien"}
		apply = swap.apply
	}
	err := s.d.Store.EditRequest(t.ID, store.Request{Kind: typed.Kind, Title: typed.Title, Description: typed.Description,
		Parent: typed.Parent}, apply)
	if err != nil {
		swap.undo()
		// The ticket is read again: it may have left, or its parents changed.
		if t, ok = s.loadTicket(r); !ok || errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		switch {
		case errors.Is(err, store.ErrNotEditable):
			gone(t)
		case errors.Is(err, store.ErrBadParent):
			typed.Parent = t.Parent
			refuse(badEditParentMsg)
		default:
			refuse("La demande n'a pas été modifiée : " + err.Error() + ".")
		}
		return
	}
	swap.discard()
	s.d.Engine.Wake() // a ticket whose parent was removed or is done starts by itself
	http.Redirect(w, r, boardSheetPath(t.ID, fromBoard(r)), http.StatusSeeOther)
}

// piecesSwap replaces the folder dir of the user's pieces by stage, keeping the old one aside until the save holds.
// The zero value does nothing.
type piecesSwap struct {
	dir, stage, aside string
	had, done         bool // there was a folder to set aside; the new one is in place
}

func (p *piecesSwap) apply() error {
	if err := os.MkdirAll(filepath.Dir(p.dir), 0o755); err != nil {
		return err
	}
	err := os.Rename(p.dir, p.aside)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	p.had = err == nil
	if err := os.Rename(p.stage, p.dir); err != nil {
		p.restore()
		return err
	}
	p.done = true
	return nil
}

func (p *piecesSwap) undo() {
	if !p.done {
		return
	}
	if err := os.Rename(p.dir, p.stage); err == nil {
		p.done = false
		p.restore()
	}
}

func (p *piecesSwap) restore() {
	if p.had {
		os.Rename(p.aside, p.dir)
	}
}

func (p *piecesSwap) discard() {
	if p.done && p.had {
		os.RemoveAll(p.aside)
	}
}

// fileSize says a size as the script of the windows does.
func fileSize(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d o", n)
	case n < 1<<20:
		return decimal(float64(n)/(1<<10)) + " Ko"
	}
	return decimal(float64(n)/(1<<20)) + " Mo"
}

// What the creation and the edit of a ticket's request share: reading the form, its checks and its staging folder.

// readRequest reads the form of a request. files are the chosen ones; unreadable is the refusal of a submission the
// server cannot read, empty otherwise. done removes the temporary files.
func readRequest(w http.ResponseWriter, r *http.Request) (files []*multipart.FileHeader, unreadable string, done func()) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBody)
	// Une requête non multipart (sans pièce jointe) reste acceptée.
	err := r.ParseMultipartForm(8 << 20)
	done = func() {
		if r.MultipartForm != nil {
			r.MultipartForm.RemoveAll()
		}
	}
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["pieces"] {
			// Sans fichier choisi, le navigateur envoie quand même une partie vide.
			if fh.Filename != "" || fh.Size > 0 {
				files = append(files, fh)
			}
		}
	}
	if err != nil && !errors.Is(err, http.ErrNotMultipart) {
		var tooBig *http.MaxBytesError
		unreadable = "L'envoi est illisible."
		if errors.As(err, &tooBig) {
			unreadable = fmt.Sprintf("L'envoi est trop volumineux : %d fichiers au plus, %d Mo au plus par fichier. Choisis de nouveau les fichiers à joindre.", maxAttachments, maxAttachmentSize>>20)
		}
	}
	return files, unreadable, done
}

const badKindMsg = "Type de ticket invalide."

func validKind(kind string) bool { return kind == "feature" || kind == "bug" }

// textError is the refusal of a title or a description, empty when both are acceptable.
func textError(title, description string) string {
	switch {
	case title == "":
		return "Le titre du ticket est obligatoire."
	case utf8.RuneCountInString(title) > maxTitle:
		return "Le titre dépasse 200 caractères."
	case utf8.RuneCountInString(description) > maxDescription:
		return "La description dépasse 20 000 caractères."
	}
	return ""
}

// parseParent reads the parent field: empty means none, anything else must be a ticket number.
func parseParent(raw string) (id int64, ok bool) {
	if raw == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func unsavedFiles(err error) string {
	return "Les fichiers n'ont pas pu être enregistrés : " + err.Error() + "."
}

// stagePieces creates a temporary folder, on the same disk as the pieces of the tickets, and has fill write in it.
// Nothing is left behind when it fails.
func (s *server) stagePieces(fill func(dir string) error) (string, error) {
	root := filepath.Dir(s.d.Engine.PiecesDir(0))
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(root, ".envoi-")
	if err != nil {
		return "", err
	}
	if err = os.Chmod(stage, 0o755); err == nil {
		err = fill(stage)
	}
	if err != nil {
		os.RemoveAll(stage)
		return "", err
	}
	return stage, nil
}
