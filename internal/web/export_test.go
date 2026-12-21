package web

import (
	"html/template"
	"mime/multipart"
	"net/http/httptest"
	"time"
)

// SetDockerTTLForTest change la durée du cache de l'état du Docker réservé et rend de quoi la remettre.
func SetDockerTTLForTest(d time.Duration) func() {
	old := dockerTTL
	dockerTTL = d
	return func() { dockerTTL = old }
}

// RenderFailure fait échouer le rendu d'une page (données du mauvais type) pour vérifier ce qu'il journalise.
func RenderFailure(d Deps) {
	s := newServer(d)
	s.pages["reglages"] = template.Must(template.New("layout.html").Parse(`{{.Absent.X}}`))
	s.render(httptest.NewRecorder(), 200, "reglages", 42)
}

// CheckAttachmentsForTest juge des fichiers décrits par leur nom et leur taille.
func CheckAttachmentsForTest(files []AttachSpec) ([]string, string) {
	var hs []*multipart.FileHeader
	for _, f := range files {
		hs = append(hs, &multipart.FileHeader{Filename: f.Name, Size: f.Size})
	}
	return checkAttachments(hs)
}

// AttachSpec décrit un fichier envoyé.
type AttachSpec struct {
	Name string
	Size int64
}
