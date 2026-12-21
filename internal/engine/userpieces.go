package engine

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// UserPiecesSub est le sous-dossier des pièces jointes par l'utilisateur, dans le dossier des pièces du ticket.
// Les agents écrivent à la racine : leurs fichiers ne peuvent pas écraser ceux de l'utilisateur.
const UserPiecesSub = "utilisateur"

// UserPiecesDir renvoie le dossier des pièces jointes par l'utilisateur à un ticket.
func (e *Engine) UserPiecesDir(ticketID int64) string {
	return filepath.Join(e.PiecesDir(ticketID), UserPiecesSub)
}

// ListUserPieces liste, triés, les fichiers ordinaires à nom sûr d'un dossier de pièces de l'utilisateur.
// Un dossier absent donne une liste vide.
func ListUserPieces(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if !e.Type().IsRegular() || n == "" || n != filepath.Base(n) || strings.HasPrefix(n, ".") || strings.ContainsAny(n, `/\`) {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
