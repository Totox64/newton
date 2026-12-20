package engine

// logErr journalise une erreur que le moteur ne peut pas remonter à quelqu'un : la boucle continue,
// mais rien ne disparaît sans trace.
func (e *Engine) logErr(what string, err error) {
	if err == nil {
		return
	}
	e.d.Log.Error(what, "erreur", err)
}
