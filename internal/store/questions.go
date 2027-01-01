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

// Answer is what the user answers to one question.
type Answer struct {
	QuestionID int64
	Text       string
}

// AskQuestions records the questions asked during a run, all or none, in the order given.
func (s *Store) AskQuestions(ticketID, runID int64, texts []string) ([]Question, error) {
	var out []Question
	err := s.inTx(func(tx *sql.Tx) error {
		at := now()
		for _, text := range texts {
			res, err := tx.Exec(`INSERT INTO questions (ticket_id, run_id, text, asked_at) VALUES (?, ?, ?, ?)`,
				ticketID, runID, text, at)
			if err != nil {
				return err
			}
			id, _ := res.LastInsertId()
			out = append(out, Question{ID: id, TicketID: ticketID, RunID: runID, Text: text})
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// AskQuestion enregistre une question posée pendant une exécution.
func (s *Store) AskQuestion(ticketID, runID int64, text string) (Question, error) {
	qs, err := s.AskQuestions(ticketID, runID, []string{text})
	if err != nil {
		return Question{}, err
	}
	return qs[0], nil
}

// pendingQuestions selects the unanswered questions of the last run of a ticket that asked any: an older question left
// without an answer never comes back. Its two parameters are both the ticket.
const pendingQuestions = `SELECT id, ticket_id, run_id, text, answer FROM questions
	WHERE ticket_id = ? AND answered_at = ''
	AND run_id = (SELECT run_id FROM questions WHERE ticket_id = ? ORDER BY id DESC LIMIT 1) ORDER BY id`

// OpenQuestions returns the questions of a ticket waiting for an answer, in the order the agent asked them.
func (s *Store) OpenQuestions(ticketID int64) ([]Question, error) {
	return scanQuestions(s.db.Query(pendingQuestions, ticketID, ticketID))
}

// QuestionsByRun returns the questions asked during a run, in order, with their answers.
func (s *Store) QuestionsByRun(runID int64) ([]Question, error) {
	return scanQuestions(s.db.Query(`SELECT id, ticket_id, run_id, text, answer FROM questions WHERE run_id = ? ORDER BY id`, runID))
}

// AnswerQuestions records the answers to the pending questions of a ticket, all or none. It reports false, writing
// nothing, unless answers names exactly those questions, each one once.
func (s *Store) AnswerQuestions(ticketID int64, answers []Answer) (bool, error) {
	done := false
	err := s.inTx(func(tx *sql.Tx) error {
		pending, err := scanQuestions(tx.Query(pendingQuestions, ticketID, ticketID))
		if err != nil {
			return err
		}
		if len(pending) == 0 || len(pending) != len(answers) {
			return nil
		}
		texts := map[int64]string{}
		for _, a := range answers {
			texts[a.QuestionID] = a.Text
		}
		// With as many answers as questions, finding every question also excludes a repeated or unknown number.
		for _, q := range pending {
			if _, ok := texts[q.ID]; !ok {
				return nil
			}
		}
		for _, q := range pending {
			if err := answerQuestion(tx, q.ID, texts[q.ID]); err != nil {
				return err
			}
		}
		done = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return done, nil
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
	return answerQuestion(s.db, id, answer)
}

// answerQuestion writes the answer to one question, in the database or a transaction.
func answerQuestion(db interface {
	Exec(string, ...any) (sql.Result, error)
}, id int64, answer string) error {
	_, err := db.Exec(`UPDATE questions SET answer = ?, answered_at = ? WHERE id = ?`, answer, now(), id)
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
	return scanQuestions(s.db.Query(`SELECT id, ticket_id, run_id, text, answer FROM questions
		WHERE ticket_id = ? AND answered_at != '' ORDER BY id`, ticketID))
}

// scanQuestions reads the questions of a query, from the database or a transaction.
func scanQuestions(rows *sql.Rows, err error) ([]Question, error) {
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
