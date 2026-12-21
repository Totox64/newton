package engine

import (
	"context"
	"fmt"
	"time"

	"newton/internal/store"
)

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

// closeRun clôt une exécution. Un échec qui n'est pas un arrêt voulu et un arrêt par le plafond mémoire laissent
// un événement. Le message de l'échec n'est pas recopié : l'événement renvoie à l'exécution, dont `runs.error`
// porte le détail.
func (e *Engine) closeRun(ctx context.Context, run store.Run, status string, o store.RunOutcome) error {
	err := e.d.Store.FinishRun(run.ID, status, o)
	if status == "failed" && ctx.Err() == nil {
		e.event(store.Event{Kind: store.EventEchec, RunID: run.ID, ProjectID: run.ProjectID, TicketID: run.TicketID, SubscriptionID: run.SubscriptionID,
			Message: fmt.Sprintf("Échec de l'exécution du %s", agentLabel(run.Agent))})
	}
	if o.OOMKills > 0 {
		e.event(store.Event{Kind: store.EventArretPlafond, RunID: run.ID, ProjectID: run.ProjectID, TicketID: run.TicketID, SubscriptionID: run.SubscriptionID,
			Message: fmt.Sprintf("Le plafond mémoire a arrêté %d processus", o.OOMKills)})
	}
	return err
}

// agentLabel nomme un agent dans les messages du journal.
func agentLabel(agent string) string {
	switch agent {
	case "eclaireur":
		return "l'Éclaireur"
	case "auditeur":
		return "l'Auditeur"
	}
	return agent
}

// pauseSub met un abonnement en pause jusqu'à until (secondes Unix) et le note au journal.
func (e *Engine) pauseSub(sub store.Subscription, until, runID int64) error {
	err := e.d.Store.SetExhaustedUntil(sub.ID, until)
	if err == nil {
		e.event(store.Event{Kind: store.EventPauseQuota, RunID: runID, SubscriptionID: sub.ID,
			Message: fmt.Sprintf("Quota atteint sur l'abonnement « %s » : pause jusqu'à %s", sub.Name, time.Unix(until, 0).UTC().Format(time.RFC3339))})
	}
	return err
}

// resumeSub note au journal la fin de la pause d'un abonnement (la pause elle-même est levée par l'appelant).
func (e *Engine) resumeSub(sub store.Subscription) {
	e.event(store.Event{Kind: store.EventRepriseQuota, SubscriptionID: sub.ID,
		Message: fmt.Sprintf("Reprise de l'abonnement « %s » : la pause de quota est levée", sub.Name)})
}

// subName rend le nom d'un abonnement pour un message du journal (« inconnu » s'il n'est plus lisible).
func (e *Engine) subName(id int64) string {
	if s, err := e.d.Store.Subscription(id); err == nil {
		return s.Name
	}
	return "inconnu"
}
