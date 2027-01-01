package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"newton/internal/store"
	"newton/internal/workflow"
)

// activeTicket renvoie un ticket non annulé.
func (e *Engine) activeTicket(id int64) (store.Ticket, error) {
	t, err := e.d.Store.Ticket(id)
	if err != nil {
		return t, err
	}
	if t.Archived {
		return t, store.ErrNotFound
	}
	return t, nil
}

// transition applique une règle du workflow à un ticket non annulé, puis réveille la boucle.
func (e *Engine) transition(id int64, rule func(store.Ticket) (store.Ticket, error)) error {
	var refused error
	_, err := e.d.Store.UpdateTicket(id, func(x *store.Ticket) {
		if x.Archived {
			refused = store.ErrNotFound
			return
		}
		next, err := rule(*x)
		if err != nil {
			refused = err
			return
		}
		*x = next
	})
	if err != nil {
		return err
	}
	if refused != nil {
		return refused
	}
	e.Wake()
	return nil
}

// Answer enregistre la réponse de l'utilisateur à la question d'un agent, sans son numéro : elle n'est acceptée que si
// une seule question attend.
func (e *Engine) Answer(ticketID int64, answer string) error {
	open, err := e.d.Store.OpenQuestions(ticketID)
	if err != nil {
		return err
	}
	if len(open) != 1 {
		// A ticket which does not exist or was cancelled says so first.
		if _, err := e.activeTicket(ticketID); err != nil {
			return err
		}
		return workflow.ErrNotWaiting
	}
	return e.AnswerAll(ticketID, []store.Answer{{QuestionID: open[0].ID, Text: answer}})
}

// AnswerAll records the answers of the user to all the pending questions of a ticket, then frees it once: the agent
// resumes its session with them at the next scheduling pass. Nothing is written unless answers names exactly the pending
// questions, none of them with an empty text.
func (e *Engine) AnswerAll(ticketID int64, answers []store.Answer) error {
	t, err := e.activeTicket(ticketID)
	if err != nil {
		return err
	}
	if t.State != "question" {
		return workflow.ErrNotWaiting
	}
	trimmed := make([]store.Answer, len(answers))
	for i, a := range answers {
		if a.Text = strings.TrimSpace(a.Text); a.Text == "" {
			return errors.New("la réponse est vide")
		}
		trimmed[i] = a
	}
	// Les réponses sont enregistrées avant de libérer le ticket : l'agent ne peut pas repartir sans elles.
	recorded, err := e.d.Store.AnswerQuestions(ticketID, trimmed)
	if err != nil {
		return err
	}
	if !recorded {
		return workflow.ErrNotWaiting
	}
	return e.transition(ticketID, func(t store.Ticket) (store.Ticket, error) {
		if t.State != "question" {
			return t, workflow.ErrNotWaiting
		}
		t.State, t.Motive = "idle", store.MotiveQuestion
		return t, nil
	})
}

// Validate valide le point d'arrêt où le ticket attend. A ticket with a defect still to be fixed goes to the Developer
// instead of the integration, even when paused.
func (e *Engine) Validate(ticketID int64) error {
	sent := false
	err := e.transition(ticketID, func(t store.Ticket) (store.Ticket, error) {
		next, err := workflow.Validate(t)
		if err != nil {
			return t, err
		}
		next, sent = workflow.TakeFindings(next)
		return next, nil
	})
	if err == nil && sent {
		e.returnForFindings(ticketID)
	}
	return err
}

// ErrTreatRefused is returned when a defect can no longer be fixed in its ticket: too late for it.
var ErrTreatRefused = errors.New("ce défaut ne peut plus être traité dans ce ticket : il est en intégration, terminé ou annulé")

// ErrTreatUnconfirmed is returned when treating a defect would send its ticket to the Developer at once and the user
// did not confirm it.
var ErrTreatUnconfirmed = errors.New("traiter ce défaut renvoie tout de suite le ticket au Développeur : une confirmation est nécessaire")

// TreatFinding has a defect reported by a ticket fixed in that ticket. No run is interrupted: a ticket whose
// development is over goes back to the Developer at once if nobody works on it, and once its run ends otherwise.
// Going back at once cannot be undone: without confirmed, nothing is changed then.
func (e *Engine) TreatFinding(ticketID, findingID int64, confirmed bool) error {
	sent := false
	err := e.d.Store.TreatFindingHere(ticketID, findingID, func(t *store.Ticket) error {
		if !workflow.CanTreatFinding(*t) {
			return ErrTreatRefused
		}
		if t.CIFix {
			// A CI fix skips the recette, which has to check this defect.
			t.CIFix, t.FixBase, t.ReviewedSHA, t.TestedSHA = false, "", "", ""
		}
		if !t.Paused {
			var next store.Ticket
			if next, sent = workflow.TakeFindings(*t); sent {
				if !confirmed {
					return ErrTreatUnconfirmed // the transaction is rolled back, mark of the defect included
				}
				*t = next
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if sent {
		e.returnForFindings(ticketID)
	}
	e.Wake()
	return nil
}

// returnForFindings dates a return to the Developer caused by a defect the user chose to have fixed in the ticket.
func (e *Engine) returnForFindings(ticketID int64) {
	e.logErr("enregistrement du retour", e.d.Store.AddReturn(ticketID, store.ReturnUtilisateur, 0))
}

// ValidateProposal fait entrer une proposition au Backlog.
func (e *Engine) ValidateProposal(ticketID int64) error {
	return e.decideProposal(ticketID, func() (bool, error) { return e.d.Store.AcceptProposal(ticketID) })
}

// RejectProposal archive une proposition avec son motif, obligatoire.
func (e *Engine) RejectProposal(ticketID int64, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return errors.New("le motif est obligatoire")
	}
	return e.decideProposal(ticketID, func() (bool, error) {
		done, err := e.d.Store.RejectProposal(ticketID, reason)
		if done {
			e.queueCleaning(ticketID)
		}
		return done, err
	})
}

// decideProposal applique une décision atomique à une proposition en attente, puis réveille la boucle.
func (e *Engine) decideProposal(ticketID int64, decide func() (bool, error)) error {
	if _, err := e.activeTicket(ticketID); err != nil {
		return err
	}
	ok, err := decide()
	if err != nil {
		return err
	}
	if !ok {
		return workflow.ErrNotWaiting
	}
	e.Wake()
	return nil
}

// RequestChange demande, à un arrêt de la spécification (maquette ou architecture), de refaire une partie de la fiche
// avec un commentaire.
// Les parties en aval sont effacées : elles seront refaites.
func (e *Engine) RequestChange(ticketID int64, part, comment string) error {
	t, err := e.activeTicket(ticketID)
	if err != nil {
		return err
	}
	sections, err := e.d.Store.Sections(ticketID)
	if err != nil {
		return err
	}
	hasDesign := sections["design"] != ""
	// Essai à blanc : rien n'est effacé si la demande est refusée.
	_, stale, err := workflow.RequestChange(t, part, comment, hasDesign)
	if err != nil {
		return err
	}
	// Les parties en aval sont effacées avant de libérer le ticket, pour ne jamais effacer une partie refaite.
	if err := e.d.Store.DeleteSections(ticketID, stale...); err != nil {
		return err
	}
	return e.transition(ticketID, func(t store.Ticket) (store.Ticket, error) {
		next, _, err := workflow.RequestChange(t, part, comment, hasDesign)
		return next, err
	})
}

// SendBack renvoie le ticket au Développeur depuis le second point d'arrêt, avec un commentaire.
func (e *Engine) SendBack(ticketID int64, comment string) error {
	if err := e.transition(ticketID, func(t store.Ticket) (store.Ticket, error) { return workflow.SendBack(t, comment) }); err != nil {
		return err
	}
	// Le retour est daté ; une écriture ratée ne défait pas l'action de l'utilisateur.
	e.logErr("enregistrement du retour", e.d.Store.AddReturn(ticketID, store.ReturnUtilisateur, 0))
	return nil
}

// AllowCIFiles autorise les modifications des fichiers de CI qui ont arrêté le ticket.
func (e *Engine) AllowCIFiles(ticketID int64) error {
	return e.transition(ticketID, workflow.AllowCIFiles)
}

// Retry relance un ticket arrêté.
func (e *Engine) Retry(ticketID int64) error {
	return e.transition(ticketID, workflow.Retry)
}

// ErrDone is returned when an action would change a finished ticket.
var ErrDone = errors.New("le ticket est terminé : cette action n'est plus possible")

// SetPaused met un ticket en pause ou le reprend. L'exécution en cours, s'il y en a une, se termine.
func (e *Engine) SetPaused(ticketID int64, paused bool) error {
	return e.transition(ticketID, func(t store.Ticket) (store.Ticket, error) {
		if t.Step == store.StepPropositions {
			return t, workflow.ErrProposal
		}
		if t.Step == "termine" {
			return t, ErrDone
		}
		t.Paused = paused
		return t, nil
	})
}

// SetTicketAutonomous règle le mode autonome d'un ticket : "oui", "non", ou "projet" pour suivre son projet.
func (e *Engine) SetTicketAutonomous(ticketID int64, mode string) error {
	var value *bool
	switch mode {
	case "oui":
		yes := true
		value = &yes
	case "non":
		no := false
		value = &no
	case "projet":
	default:
		return fmt.Errorf("mode autonome %q inconnu", mode)
	}
	return e.transition(ticketID, func(t store.Ticket) (store.Ticket, error) {
		if t.Step == "termine" {
			return t, ErrDone
		}
		t.Autonomous = value
		return t, nil
	})
}

// SetProjectAutonomous règle le mode autonome par défaut des tickets d'un projet.
func (e *Engine) SetProjectAutonomous(projectID int64, on bool) error {
	if _, err := e.d.Store.Project(projectID); err != nil {
		return err
	}
	if err := e.d.Store.SetProjectAutonomous(projectID, on); err != nil {
		return err
	}
	e.Wake()
	return nil
}

// RedoLaunchSheet demande à l'Éclaireur de réécrire la fiche de lancement d'un projet.
func (e *Engine) RedoLaunchSheet(projectID int64) error {
	if _, err := e.d.Store.Project(projectID); err != nil {
		return err
	}
	e.mu.Lock()
	delete(e.scoutTries, projectID)
	e.mu.Unlock()
	if err := e.d.Store.ResetLaunch(projectID); err != nil {
		return err
	}
	e.Wake()
	return nil
}

// SetMergeMethod règle la méthode de fusion des PR d'un projet : "squash", "merge" ou "rebase".
func (e *Engine) SetMergeMethod(projectID int64, method string) error {
	if _, err := e.d.Store.Project(projectID); err != nil {
		return err
	}
	if err := e.d.Store.SetMergeMethod(projectID, method); err != nil {
		return err
	}
	e.Wake()
	return nil
}

// MoveFirst fait passer un ticket devant les autres tickets de son projet.
func (e *Engine) MoveFirst(ticketID int64) error {
	t, err := e.activeTicket(ticketID)
	if err != nil {
		return err
	}
	if t.Step == "termine" {
		return ErrDone
	}
	if err := e.d.Store.MoveFirst(ticketID); err != nil {
		return err
	}
	e.moved(t.ProjectID)
	return nil
}

// ErrMoveRefused is returned when the board the user dragged a card on no longer matches the tickets.
var ErrMoveRefused = errors.New("déplacement impossible : le tableau a changé")

// MoveBefore places a ticket just before another one in the column step, or at the bottom of it when beforeID is 0.
func (e *Engine) MoveBefore(ticketID, beforeID int64, step string) error {
	t, err := e.activeTicket(ticketID)
	if err != nil {
		return err
	}
	ok, err := e.d.Store.MoveBefore(ticketID, beforeID, step)
	if err != nil {
		return err
	}
	if !ok {
		return ErrMoveRefused
	}
	e.moved(t.ProjectID)
	return nil
}

// ErrPrioDone is returned when the PRIO tag of a finished ticket would change.
var ErrPrioDone = errors.New("le ticket est terminé : son tag PRIO ne se change plus")

// SetTicketPrio sets or removes the PRIO tag. It applies at once to the waiting commands of the ticket and to the
// next launches; a run in progress is neither stopped nor restarted.
func (e *Engine) SetTicketPrio(ticketID int64, on bool) error {
	t, err := e.activeTicket(ticketID)
	if err != nil {
		return err
	}
	if err := e.transition(ticketID, func(x store.Ticket) (store.Ticket, error) {
		if x.Step == "termine" {
			return x, ErrPrioDone
		}
		x.Prio = on
		return x, nil
	}); err != nil {
		return err
	}
	e.moved(t.ProjectID)
	return nil
}

// moved applies a change of order to the command queue and to the next launches.
func (e *Engine) moved(projectID int64) {
	e.measure.reposition(projectID)
	e.Wake()
}

// Cancel annule un ticket : son exécution en cours est arrêtée et il est archivé. ctx borne l'attente de
// l'arrêt de l'agent. Le nettoyage (PR, branches, worktree) se fait ensuite en tâche de fond, par la boucle :
// l'annulation ne fait aucun appel à la plateforme ni à git.
func (e *Engine) Cancel(ctx context.Context, ticketID int64) error {
	t, err := e.activeTicket(ticketID)
	if err != nil {
		return err
	}
	if t.Step == store.StepPropositions {
		return workflow.ErrProposal
	}
	// Archivé d'abord : dès cet instant, plus rien n'est lancé ni écrit pour ce ticket.
	// The step is checked in the same write: the ticket may finish after the read above.
	done := false
	if _, err := e.d.Store.UpdateTicket(ticketID, func(x *store.Ticket) {
		if x.Step == "termine" {
			done = true
			return
		}
		x.Archived = true
	}); err != nil {
		return err
	}
	if done {
		return ErrDone
	}
	// Noted before the wait for the agent: the cleaning itself waits until nothing runs on the ticket.
	e.queueCleaning(ticketID)
	e.mu.Lock()
	r, running := e.runs[ticketID]
	e.mu.Unlock()
	if running {
		r.cancel()
		select {
		case <-r.done:
		case <-ctx.Done():
			return fmt.Errorf("l'agent ne s'est pas arrêté à temps : %w", ctx.Err())
		}
	}
	// A ticket waiting for an answer or for the quota has no run to delete its temporary files.
	e.removeTmp(e.ticketTmp(ticketID))
	if _, err := e.d.Store.UpdateTicket(ticketID, func(x *store.Ticket) { x.State = "idle" }); err != nil {
		return err
	}
	e.Wake()
	return nil
}
