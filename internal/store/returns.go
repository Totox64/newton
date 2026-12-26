package store

import "time"

// Origines d'un retour vers le Développeur.
const (
	ReturnRelecteur   = "relecteur"
	ReturnTesteur     = "testeur"
	ReturnCI          = "ci"
	ReturnConflit     = "conflit"
	ReturnUtilisateur = "utilisateur"
	// ReturnEarlyConflict: conflict with the main branch found before the review or the acceptance test.
	ReturnEarlyConflict = "conflit anticipé"
	// ReturnDiscussion: unresolved discussion threads on the pull request.
	ReturnDiscussion = "discussion"
)

// Return est un retour daté d'un ticket vers le Développeur. RunID vaut 0 quand aucune exécution ne l'a rendu.
type Return struct {
	ID, TicketID, RunID int64
	Origin              string
	At                  time.Time
}

// AddReturn enregistre un retour du ticket vers le Développeur. Il n'est jamais effacé.
func (s *Store) AddReturn(ticketID int64, origin string, runID int64) error {
	var run any
	if runID != 0 {
		run = runID
	}
	_, err := s.db.Exec(`INSERT INTO ticket_returns (ticket_id, origin, run_id, at) VALUES (?, ?, ?, ?)`, ticketID, origin, run, now())
	return mapErr(err)
}

// Returns rend les retours d'un ticket, dans l'ordre.
func (s *Store) Returns(ticketID int64) ([]Return, error) {
	rows, err := s.db.Query(`SELECT id, ticket_id, COALESCE(run_id, 0), origin, at FROM ticket_returns WHERE ticket_id = ? ORDER BY id`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Return
	for rows.Next() {
		var r Return
		var at string
		if err := rows.Scan(&r.ID, &r.TicketID, &r.RunID, &r.Origin, &at); err != nil {
			return nil, err
		}
		r.At, _ = time.Parse(time.RFC3339, at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RunQuestions rend le nombre de questions posées par une exécution (0 si aucune).
func (s *Store) RunQuestions(runID int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COALESCE((SELECT questions FROM run_questions WHERE run_id = ?), 0)`, runID).Scan(&n)
	return n, err
}
