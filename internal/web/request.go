package web

import (
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"unicode/utf8"
)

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
