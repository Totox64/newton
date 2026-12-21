package engine

import "newton/internal/store"

// logErr journalise une erreur que le moteur ne peut pas remonter à quelqu'un : la boucle continue,
// mais rien ne disparaît sans trace.
func (e *Engine) logErr(what string, err error) {
	if err == nil {
		return
	}
	e.d.Log.Error(what, "erreur", err)
}

// event écrit un événement au journal technique, à l'heure du moteur. Les messages sont rédigés par Newton :
// jamais de texte venu du CLI, de git, de gh, d'une commande ou d'une fiche de lancement.
func (e *Engine) event(ev store.Event) {
	if e.journal == nil {
		return
	}
	if ev.At.IsZero() {
		ev.At = e.d.Now()
	}
	e.journal.Record(ev)
}
