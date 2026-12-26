package store

import (
	"database/sql"
	"errors"
	"time"
)

// Types d'événements du journal technique (liste fermée, reprise par une contrainte de la table).
const (
	EventErreurServeur     = "erreur_serveur"
	EventEchec             = "echec"
	EventRelance           = "relance"
	EventPauseQuota        = "pause_quota"
	EventRepriseQuota      = "reprise_quota"
	EventBascule           = "bascule"
	EventRepliSessionNeuve = "repli_session_neuve"
	EventArretPlafond      = "arret_plafond"
	EventCommandeForcee    = "commande_forcee"
	EventMajDebut          = "maj_debut"
	EventMajReussie        = "maj_reussie"
	EventMajEchec          = "maj_echec"
	EventRetourArriere     = "retour_arriere"
	EventAttenteInactive   = "attente_inactive"
	// CI rerun: asked, then its outcome. Kept apart from EventRelance to be counted on their own.
	EventRelanceCI           = "relance_ci"
	EventRelanceCIVerte      = "relance_ci_verte"
	EventRelanceCIEchec      = "relance_ci_echec"
	EventRelanceCIImpossible = "relance_ci_impossible"
	// Launches suspended while an update waits for a calm moment: one start, one end.
	EventSuspensionDebut = "suspension_debut"
	EventSuspensionFin   = "suspension_fin"
	// GitHub refused to merge a pull request by itself, and discussion threads sent a ticket back to the Developer.
	EventFusionAutoRefusee = "fusion_auto_refusee"
	EventRetourDiscussion  = "retour_discussion"
)

// EventRetention est la durée de conservation des événements du journal technique.
// Seuls les événements sont purgés (au démarrage) : mesures, exécutions, questions et retours restent.
const EventRetention = 90 * 24 * time.Hour

// Event est une ligne du journal technique. Un identifiant à 0 veut dire « aucun » (NULL en base).
// Le message est écrit par Newton : il ne recopie ni sortie de CLI, ni commande, ni fiche de lancement.
type Event struct {
	ID                                         int64
	At                                         time.Time
	Kind, Message                              string
	ProjectID, TicketID, RunID, SubscriptionID int64
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// AddEvent enregistre un événement. Une date nulle prend l'heure courante ; le projet et l'abonnement sont déduits
// du ticket ou de l'exécution quand ils ne sont pas donnés.
func (s *Store) AddEvent(e Event) error {
	at := now()
	if !e.At.IsZero() {
		at = e.At.UTC().Format(time.RFC3339)
	}
	if e.RunID != 0 {
		var tk, pr, sub int64
		if err := s.db.QueryRow(`SELECT COALESCE(ticket_id, 0), project_id, subscription_id FROM runs WHERE id = ?`, e.RunID).Scan(&tk, &pr, &sub); err == nil {
			if e.TicketID == 0 {
				e.TicketID = tk
			}
			if e.ProjectID == 0 {
				e.ProjectID = pr
			}
			if e.SubscriptionID == 0 {
				e.SubscriptionID = sub
			}
		}
	}
	if e.ProjectID == 0 && e.TicketID != 0 {
		s.db.QueryRow(`SELECT project_id FROM tickets WHERE id = ?`, e.TicketID).Scan(&e.ProjectID)
	}
	_, err := s.db.Exec(`INSERT INTO events (at, kind, message, project_id, ticket_id, run_id, subscription_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		at, e.Kind, e.Message, nullID(e.ProjectID), nullID(e.TicketID), nullID(e.RunID), nullID(e.SubscriptionID))
	return mapErr(err)
}

// Events rend tous les événements, du plus ancien au plus récent.
func (s *Store) Events() ([]Event, error) { return s.events("") }

// EventsByTicket returns the events of a ticket, oldest first.
func (s *Store) EventsByTicket(ticketID int64) ([]Event, error) {
	return s.events("WHERE ticket_id = ?", ticketID)
}

// events reads the events matching where, a constant clause, oldest first.
func (s *Store) events(where string, args ...any) ([]Event, error) {
	rows, err := s.db.Query(`SELECT id, at, kind, message, COALESCE(project_id, 0), COALESCE(ticket_id, 0), COALESCE(run_id, 0),
		COALESCE(subscription_id, 0) FROM events `+where+` ORDER BY at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var at string
		if err := rows.Scan(&e.ID, &at, &e.Kind, &e.Message, &e.ProjectID, &e.TicketID, &e.RunID, &e.SubscriptionID); err != nil {
			return nil, err
		}
		e.At, _ = time.Parse(time.RFC3339, at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// SuspensionOpen reports whether the last suspension event is a start: its end is not written yet.
func (s *Store) SuspensionOpen() (bool, error) {
	var kind string
	err := s.db.QueryRow(`SELECT kind FROM events WHERE kind IN (?, ?) ORDER BY id DESC LIMIT 1`,
		EventSuspensionDebut, EventSuspensionFin).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return kind == EventSuspensionDebut, err
}

// PurgeEvents supprime les événements antérieurs à la date donnée et rend leur nombre. Elle ne touche que `events`.
func (s *Store) PurgeEvents(before time.Time) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM events WHERE at < ?`, before.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SubscriptionTokens rend les tokens de tous les abonnements, pour les masquer dans le journal.
func (s *Store) SubscriptionTokens() ([]string, error) {
	rows, err := s.db.Query(`SELECT token FROM subscriptions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
