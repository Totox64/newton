package web

import (
	"html/template"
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
