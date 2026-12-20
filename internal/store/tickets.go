package store

import (
	"fmt"
	"strings"
)

// Ticket est une feature ou un bug d'un projet.
type Ticket struct {
	ID, ProjectID                                        int64
	Kind, Title, Description, Step, State, Branch, Error string
}

const ticketCols = `id, project_id, kind, title, description, step, state, branch, error`

func scanTicket(row interface{ Scan(...any) error }) (Ticket, error) {
	var t Ticket
	err := row.Scan(&t.ID, &t.ProjectID, &t.Kind, &t.Title, &t.Description, &t.Step, &t.State, &t.Branch, &t.Error)
	return t, mapErr(err)
}

// CreateTicket crée un ticket dans le backlog. kind vaut "feature" ou "bug".
func (s *Store) CreateTicket(projectID int64, kind, title, description string) (Ticket, error) {
	res, err := s.db.Exec(`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (?, ?, ?, ?, ?)`,
		projectID, kind, title, description, now())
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

// TicketsByProject liste les tickets d'un projet, du plus ancien au plus récent.
func (s *Store) TicketsByProject(projectID int64) ([]Ticket, error) {
	rows, err := s.db.Query(`SELECT `+ticketCols+` FROM tickets WHERE project_id = ? ORDER BY id`, projectID)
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

// SetTicket fixe l'étape, l'état, la branche et l'erreur d'un ticket.
func (s *Store) SetTicket(id int64, step, state, branch, errMsg string) error {
	_, err := s.db.Exec(`UPDATE tickets SET step = ?, state = ?, branch = ?, error = ? WHERE id = ?`,
		step, state, branch, errMsg, id)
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
