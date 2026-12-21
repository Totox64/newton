package store

import (
	"database/sql"
	"fmt"
	"time"
)

// StepPropositions est l'étape, avant le Backlog, où un ticket attend la décision de l'utilisateur. Elle est absente
// des étapes du workflow : une proposition ne démarre jamais.
const StepPropositions = "propositions"

// CaptureName est le nom du fichier de la capture jointe à une proposition, dans le dossier CaptureSub des
// pièces du ticket : à part des captures de recette.
const (
	CaptureName = "capture.png"
	CaptureSub  = "auditeur"
)

// Bornes, en caractères, du titre et de la description d'un ticket.
const (
	MaxTitle       = 200
	MaxDescription = 20_000
)

// Origin dit ce qui a produit une proposition : la référence de l'audit et la passe.
type Origin struct{ Audit, Pass string }

// Rejection est une proposition rejetée, gardée pour ne pas être proposée de nouveau.
type Rejection struct {
	Title, Description, Reason string
	At                         time.Time
	Origin                     Origin
}

// CreateProposal crée une proposition, en dernier des tickets de son projet. kind vaut "feature" ou "bug".
func (s *Store) CreateProposal(projectID int64, kind, title, description string, origin Origin) (Ticket, error) {
	var id int64
	err := s.inTx(func(tx *sql.Tx) (err error) {
		id, err = insertProposal(tx, projectID, kind, title, description, origin)
		return err
	})
	if err != nil {
		return Ticket{}, fmt.Errorf("création de la proposition : %w", mapErr(err))
	}
	return s.Ticket(id)
}

// insertProposal crée une proposition dans la transaction tx et rend son numéro.
func insertProposal(tx *sql.Tx, projectID int64, kind, title, description string, origin Origin) (int64, error) {
	res, err := tx.Exec(`INSERT INTO tickets (project_id, kind, title, description, step, created_at, position)
		VALUES (?, ?, ?, ?, ?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM tickets WHERE project_id = ?))`,
		projectID, kind, title, description, StepPropositions, now(), projectID)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	_, err = tx.Exec(`INSERT INTO proposals (ticket_id, origin_audit, origin_pass) VALUES (?, ?, ?)`, id, origin.Audit, origin.Pass)
	return id, err
}

// AcceptProposal fait entrer la proposition au Backlog, en dernier. Elle rend false si le ticket n'est pas une
// proposition en attente. Une seule requête : deux appels simultanés ne peuvent pas réussir tous les deux.
func (s *Store) AcceptProposal(id int64) (bool, error) {
	return changedOne(s.db.Exec(`UPDATE tickets SET step = 'backlog', state = 'idle', position =
			(SELECT COALESCE(MAX(position), 0) + 1 FROM tickets WHERE project_id = (SELECT project_id FROM tickets WHERE id = ?))
		WHERE id = ? AND archived = 0 AND step = ?`, id, id, StepPropositions))
}

// RejectProposal archive la proposition avec son motif et la date du rejet. Elle rend false si le ticket n'est pas
// une proposition en attente.
func (s *Store) RejectProposal(id int64, reason string) (bool, error) {
	var done bool
	err := s.inTx(func(tx *sql.Tx) error {
		var err error
		done, err = changedOne(tx.Exec(`UPDATE tickets SET archived = 1 WHERE id = ? AND archived = 0 AND step = ?`, id, StepPropositions))
		if err != nil || !done {
			return err
		}
		_, err = tx.Exec(`INSERT INTO proposals (ticket_id, reject_reason, rejected_at) VALUES (?, ?, ?)
			ON CONFLICT (ticket_id) DO UPDATE SET reject_reason = excluded.reject_reason, rejected_at = excluded.rejected_at`,
			id, reason, time.Now().UnixNano())
		return err
	})
	return done && err == nil, err
}

// inTx exécute fn dans une transaction. fn ne passe que par tx : la transaction tient la seule connexion.
func (s *Store) inTx(fn func(tx *sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func changedOne(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Rejections liste les propositions rejetées d'un projet, la plus récente d'abord.
func (s *Store) Rejections(projectID int64) ([]Rejection, error) {
	rows, err := s.db.Query(`SELECT t.title, t.description, p.reject_reason, p.rejected_at, p.origin_audit, p.origin_pass
		FROM proposals p JOIN tickets t ON t.id = p.ticket_id
		WHERE t.project_id = ? AND p.rejected_at != 0 ORDER BY p.rejected_at DESC, t.id DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rejection
	for rows.Next() {
		var r Rejection
		var at int64
		if err := rows.Scan(&r.Title, &r.Description, &r.Reason, &at, &r.Origin.Audit, &r.Origin.Pass); err != nil {
			return nil, err
		}
		r.At = time.Unix(0, at)
		out = append(out, r)
	}
	return out, rows.Err()
}
