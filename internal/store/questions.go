package store

import (
	"database/sql"
	"errors"
)

// Question est une demande d'un agent à l'utilisateur.
type Question struct {
	ID, TicketID, RunID int64
	Text, Answer        string
}

// AskQuestion enregistre une question posée pendant une exécution.
func (s *Store) AskQuestion(ticketID, runID int64, text string) (Question, error) {
	res, err := s.db.Exec(`INSERT INTO questions (ticket_id, run_id, text, asked_at) VALUES (?, ?, ?, ?)`,
		ticketID, runID, text, now())
	if err != nil {
		return Question{}, mapErr(err)
	}
	id, _ := res.LastInsertId()
	return Question{ID: id, TicketID: ticketID, RunID: runID, Text: text}, nil
}

// OpenQuestion renvoie la question sans réponse du ticket, s'il y en a une.
func (s *Store) OpenQuestion(ticketID int64) (Question, bool, error) {
	var q Question
	err := s.db.QueryRow(`SELECT id, ticket_id, run_id, text FROM questions
		WHERE ticket_id = ? AND answered_at = '' ORDER BY id DESC LIMIT 1`, ticketID).
		Scan(&q.ID, &q.TicketID, &q.RunID, &q.Text)
	if errors.Is(err, sql.ErrNoRows) {
		return Question{}, false, nil
	}
	return q, err == nil, err
}

// AnswerQuestion enregistre la réponse de l'utilisateur.
func (s *Store) AnswerQuestion(id int64, answer string) error {
	_, err := s.db.Exec(`UPDATE questions SET answer = ?, answered_at = ? WHERE id = ?`, answer, now(), id)
	return err
}
