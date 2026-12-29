package store

import "time"

// endedWhere selects the closed tickets: done, cancelled or rejected proposals.
const endedWhere = `(tickets.archived = 1 OR tickets.step = 'termine')`

// EndedTicket is a closed ticket whose files may be cleaned.
type EndedTicket struct {
	ID       int64
	Project  string // name of its project
	ClosedAt int64  // Unix seconds, 0 when unknown
}

// DateClosures dates at now every closed ticket which has no date yet. A known date never changes.
func (s *Store) DateClosures(now time.Time) error {
	_, err := s.db.Exec(`INSERT INTO ticket_closures (ticket_id, at)
		SELECT id, ? FROM tickets WHERE `+endedWhere+`
			AND NOT EXISTS (SELECT 1 FROM ticket_merges m WHERE m.ticket_id = tickets.id AND m.at != 0)
		ON CONFLICT (ticket_id) DO NOTHING`, now.Unix())
	return err
}

// EndedTickets lists the closed tickets, by number. The date of closure is that of the merge when there is one.
func (s *Store) EndedTickets() ([]EndedTicket, error) {
	rows, err := s.db.Query(`SELECT tickets.id, projects.name, COALESCE(
			NULLIF((SELECT at FROM ticket_merges WHERE ticket_id = tickets.id), 0),
			(SELECT at FROM ticket_closures WHERE ticket_id = tickets.id), 0)
		FROM tickets JOIN projects ON projects.id = tickets.project_id
		WHERE ` + endedWhere + ` ORDER BY tickets.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EndedTicket
	for rows.Next() {
		var t EndedTicket
		if err := rows.Scan(&t.ID, &t.Project, &t.ClosedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
