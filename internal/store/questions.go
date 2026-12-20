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

// QuestionByRun renvoie la question posée pendant une exécution, s'il y en a une.
func (s *Store) QuestionByRun(runID int64) (Question, bool, error) {
	var q Question
	err := s.db.QueryRow(`SELECT id, ticket_id, run_id, text, answer FROM questions WHERE run_id = ? ORDER BY id DESC LIMIT 1`, runID).
		Scan(&q.ID, &q.TicketID, &q.RunID, &q.Text, &q.Answer)
	if errors.Is(err, sql.ErrNoRows) {
		return Question{}, false, nil
	}
	return q, err == nil, err
}

// AnsweredQuestions liste les questions d'un ticket auxquelles l'utilisateur a répondu, dans l'ordre.
func (s *Store) AnsweredQuestions(ticketID int64) ([]Question, error) {
	rows, err := s.db.Query(`SELECT id, ticket_id, run_id, text, answer FROM questions
		WHERE ticket_id = ? AND answered_at != '' ORDER BY id`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Question
	for rows.Next() {
		var q Question
		if err := rows.Scan(&q.ID, &q.TicketID, &q.RunID, &q.Text, &q.Answer); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}
