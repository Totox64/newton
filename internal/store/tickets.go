package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// Ticket est une feature ou un bug d'un projet.
type Ticket struct {
	ID, ProjectID                                        int64
	Kind, Title, Description, Step, State, Branch, Error string

	Agent      string // agent qui doit travailler ou travaille, vide sinon
	Autonomous *bool  // mode autonome du ticket ; nil = suit le projet
	Paused     bool
	Archived   bool // ticket annulé
	TouchesUI  bool // la spec dit que le ticket change l'interface
	Returns    int  // retours du Relecteur ou du Testeur vers le Développeur
	Retries    int  // relances automatiques de l'exécution en cours
	Position   int64
	Feedback   string // commentaire de l'utilisateur pour la prochaine exécution
}

const ticketCols = `id, project_id, kind, title, description, step, state, branch, error,
	agent, autonomous, paused, archived, touches_ui, returns, retries, position, feedback`

func scanTicket(row interface{ Scan(...any) error }) (Ticket, error) {
	var (
		t    Ticket
		auto sql.NullBool
	)
	err := row.Scan(&t.ID, &t.ProjectID, &t.Kind, &t.Title, &t.Description, &t.Step, &t.State, &t.Branch, &t.Error,
		&t.Agent, &auto, &t.Paused, &t.Archived, &t.TouchesUI, &t.Returns, &t.Retries, &t.Position, &t.Feedback)
	if auto.Valid {
		t.Autonomous = &auto.Bool
	}
	return t, mapErr(err)
}

// CreateTicket crée un ticket en dernier du Backlog de son projet. kind vaut "feature" ou "bug".
func (s *Store) CreateTicket(projectID int64, kind, title, description string) (Ticket, error) {
	res, err := s.db.Exec(`INSERT INTO tickets (project_id, kind, title, description, created_at, position)
		VALUES (?, ?, ?, ?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM tickets WHERE project_id = ?))`,
		projectID, kind, title, description, now(), projectID)
	if err != nil {
		return Ticket{}, fmt.Errorf("création du ticket : %w", mapErr(err))
	}
	id, _ := res.LastInsertId()
	return s.Ticket(id)
}

// Ticket renvoie un ticket.
func (s *Store) Ticket(id int64) (Ticket, error) {
	return scanTicket(s.db.QueryRow(`SELECT `+ticketCols+` FROM tickets WHERE id = ?`, id))
}

func (s *Store) tickets(query string, args ...any) ([]Ticket, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ticket
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// TicketsByProject liste les tickets non annulés d'un projet, dans l'ordre choisi par l'utilisateur.
func (s *Store) TicketsByProject(projectID int64) ([]Ticket, error) {
	return s.tickets(`SELECT `+ticketCols+` FROM tickets WHERE project_id = ? AND archived = 0 ORDER BY position, id`, projectID)
}

// ActiveTickets liste les tickets non annulés de tous les projets.
func (s *Store) ActiveTickets() ([]Ticket, error) {
	return s.tickets(`SELECT ` + ticketCols + ` FROM tickets WHERE archived = 0 ORDER BY id`)
}

// Claim passe le ticket à l'état "running" si son état courant est dans from.
// Une seule requête : deux appels simultanés ne peuvent pas réussir tous les deux.
func (s *Store) Claim(id int64, from ...string) (bool, error) {
	if len(from) == 0 {
		return false, nil
	}
	args := []any{id}
	for _, f := range from {
		args = append(args, f)
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(from)), ",")
	res, err := s.db.Exec(`UPDATE tickets SET state = 'running', error = '' WHERE id = ? AND state IN (`+marks+`)`, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// UpdateTicket relit le ticket, applique fn et enregistre le résultat, dans une transaction.
// fn ne peut pas changer l'identité du ticket (projet, type, titre, description).
func (s *Store) UpdateTicket(id int64, fn func(*Ticket)) (Ticket, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()
	t, err := scanTicket(tx.QueryRow(`SELECT `+ticketCols+` FROM tickets WHERE id = ?`, id))
	if err != nil {
		return Ticket{}, err
	}
	frozen := t
	fn(&t)
	t.ID, t.ProjectID, t.Kind, t.Title, t.Description = frozen.ID, frozen.ProjectID, frozen.Kind, frozen.Title, frozen.Description
	var auto any
	if t.Autonomous != nil {
		auto = *t.Autonomous
	}
	if _, err := tx.Exec(`UPDATE tickets SET step = ?, state = ?, branch = ?, error = ?, agent = ?, autonomous = ?,
		paused = ?, archived = ?, touches_ui = ?, returns = ?, retries = ?, position = ?, feedback = ? WHERE id = ?`,
		t.Step, t.State, t.Branch, t.Error, t.Agent, auto,
		t.Paused, t.Archived, t.TouchesUI, t.Returns, t.Retries, t.Position, t.Feedback, id); err != nil {
		return Ticket{}, err
	}
	return t, tx.Commit()
}

// SetTicket fixe l'étape, l'état, la branche et l'erreur d'un ticket.
// Gardé pour l'ancien moteur ; UpdateTicket le remplace.
func (s *Store) SetTicket(id int64, step, state, branch, errMsg string) error {
	_, err := s.UpdateTicket(id, func(t *Ticket) { t.Step, t.State, t.Branch, t.Error = step, state, branch, errMsg })
	return err
}

// MoveFirst place le ticket en tête des tickets de son projet.
func (s *Store) MoveFirst(ticketID int64) error {
	_, err := s.db.Exec(`UPDATE tickets SET position =
		(SELECT COALESCE(MIN(position), 0) - 1 FROM tickets WHERE project_id = (SELECT project_id FROM tickets WHERE id = ?))
		WHERE id = ?`, ticketID, ticketID)
	return err
}

// PutSection écrit ou remplace une partie de la fiche.
func (s *Store) PutSection(ticketID int64, part, content string) error {
	_, err := s.db.Exec(`INSERT INTO sections (ticket_id, part, content, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (ticket_id, part) DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`,
		ticketID, part, content, now())
	if err != nil {
		return fmt.Errorf("écriture de la partie %q : %w", part, err)
	}
	return nil
}

// Sections renvoie les parties écrites de la fiche, par nom de partie.
func (s *Store) Sections(ticketID int64) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT part, content FROM sections WHERE ticket_id = ?`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var part, content string
		if err := rows.Scan(&part, &content); err != nil {
			return nil, err
		}
		out[part] = content
	}
	return out, rows.Err()
}

// DeleteSections efface des parties de la fiche.
func (s *Store) DeleteSections(ticketID int64, parts ...string) error {
	for _, part := range parts {
		if _, err := s.db.Exec(`DELETE FROM sections WHERE ticket_id = ? AND part = ?`, ticketID, part); err != nil {
			return err
		}
	}
	return nil
}
