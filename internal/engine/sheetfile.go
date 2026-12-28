package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"newton/internal/store"
)

// sheetSub is the subfolder of a ticket's pieces where Newton writes the files its runs read. It is not at the root,
// whose files are listed on the ticket page.
const sheetSub = "newton"

// writeSheetFile writes the whole sheet, with all its passes, where the run of a fix can read it, and returns the
// path.
func (e *Engine) writeSheetFile(ticketID int64, b Brief) (string, error) {
	var s strings.Builder
	writeSheet(&s, b)
	return e.writeNewtonFile(ticketID, "fiche.md", s.String())
}

// stepNames are the names of the columns, as the user reads them.
var stepNames = map[string]string{
	store.StepPropositions: "Propositions", "backlog": "Backlog", "specification": "Spécification",
	"developpement": "Développement", "revue": "Revue", "recette": "Recette", "integration": "Intégration",
}

// writeTicketsFile writes the other open tickets of the project, from the proposals to the integration, where a run
// can read them before it reports a defect. It returns the path, empty when there is no such ticket.
func (e *Engine) writeTicketsFile(t store.Ticket) (string, error) {
	tickets, err := e.d.Store.TicketsByProject(t.ProjectID) // without the cancelled ones
	if err != nil {
		return "", err
	}
	var s strings.Builder
	s.WriteString("# Tickets en cours du projet\n")
	n := 0
	for _, x := range tickets {
		if x.ID == t.ID || x.Step == "termine" {
			continue
		}
		n++
		fmt.Fprintf(&s, "\n## #%d — %s\nType : %s · Étape : %s", x.ID, oneLine(x.Title), x.Kind, stepNames[x.Step])
		if x.Paused {
			s.WriteString(" · en pause")
		}
		if x.WaitsParent {
			fmt.Fprintf(&s, " · en attente du ticket #%d", x.Parent)
		}
		fmt.Fprintf(&s, "\n\n%s\n", quote(x.Description))
	}
	if n == 0 {
		s.WriteString("\nAucun.\n")
	}
	path, err := e.writeNewtonFile(t.ID, "tickets.md", s.String())
	if n == 0 {
		path = ""
	}
	return path, err
}

// writeReportedFile writes every defect the ticket already reported, whatever its part, pass or state, where a run can
// read them before it reports one. It returns the path, empty when there is none, and then writes nothing.
func (e *Engine) writeReportedFile(t store.Ticket) (string, error) {
	found, err := e.d.Store.Findings(t.ID)
	if err != nil || len(found) == 0 {
		return "", err
	}
	var s strings.Builder
	s.WriteString("# Défauts déjà signalés par ce ticket\n")
	for _, f := range found {
		fmt.Fprintf(&s, "\n## %s\n\n%s\n", oneLine(f.Title), quote(f.Description))
	}
	return e.writeNewtonFile(t.ID, "defauts.md", s.String())
}

// writeNewtonFile writes a file of the sheetSub folder of a ticket and returns its path. Agents can write in the pieces
// folder: whatever they left there is removed rather than written through.
func (e *Engine) writeNewtonFile(ticketID int64, name, content string) (string, error) {
	dir := filepath.Join(e.PiecesDir(ticketID), sheetSub)
	if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
		if err := os.Remove(dir); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return path, os.WriteFile(path, []byte(content), 0o644)
}
