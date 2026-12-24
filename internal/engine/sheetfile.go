package engine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// sheetSub is the subfolder of a ticket's pieces where Newton writes the full sheet. It is not at the root, whose
// files are listed on the ticket page.
const sheetSub = "newton"

// writeSheetFile writes the whole sheet, with all its passes, where the run of a fix can read it, and returns the
// path. Agents can write in the pieces folder: whatever they left there is removed rather than written through.
func (e *Engine) writeSheetFile(ticketID int64, b Brief) (string, error) {
	dir := filepath.Join(e.PiecesDir(ticketID), sheetSub)
	if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
		if err := os.Remove(dir); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "fiche.md")
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	var s strings.Builder
	writeSheet(&s, b)
	return path, os.WriteFile(path, []byte(s.String()), 0o644)
}
