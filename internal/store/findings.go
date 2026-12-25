package store

// Finding is a defect an agent reported outside the scope of its ticket.
type Finding struct {
	ID, TicketID       int64 // TicketID is the ticket whose run reported it
	Part               string
	Pass               int // pass of the part that reported it
	Title, Description string
	Dismissed          bool // set aside by the user
}

const findingCols = `id, ticket_id, part, pass, title, description, dismissed`

func scanFinding(row interface{ Scan(...any) error }) (Finding, error) {
	var f Finding
	err := row.Scan(&f.ID, &f.TicketID, &f.Part, &f.Pass, &f.Title, &f.Description, &f.Dismissed)
	return f, mapErr(err)
}

// Findings returns the defects reported by a ticket, oldest first.
func (s *Store) Findings(ticketID int64) ([]Finding, error) {
	rows, err := s.db.Query(`SELECT `+findingCols+` FROM findings WHERE ticket_id = ? ORDER BY id`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Finding
	for rows.Next() {
		f, err := scanFinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
