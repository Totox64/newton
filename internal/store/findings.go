package store

import (
	"database/sql"
	"errors"
	"fmt"
)

var (
	// ErrFindingTaken: the defect already has a ticket which is not cancelled.
	ErrFindingTaken = errors.New("ce défaut a déjà un ticket")
	// ErrFindingDismissed: the defect was set aside by the user.
	ErrFindingDismissed = errors.New("ce défaut a été écarté")
)

// Finding is a defect an agent reported outside the scope of its ticket.
type Finding struct {
	ID, TicketID       int64 // TicketID is the ticket whose run reported it
	Part               string
	Pass               int // pass of the part that reported it
	Title, Description string
	Dismissed          bool  // set aside by the user
	Created            int64 // latest ticket created from it, cancelled or not; 0 if none
	// Existing is the ticket the agent named as already being about this defect, cancelled or not since; 0 if none.
	Existing int64
}

const findingCols = `id, ticket_id, part, pass, title, description, dismissed,
	COALESCE((SELECT MAX(ticket_id) FROM finding_tickets WHERE finding_id = findings.id), 0),
	COALESCE(existing_id, 0)`

func scanFinding(row interface{ Scan(...any) error }) (Finding, error) {
	var f Finding
	err := row.Scan(&f.ID, &f.TicketID, &f.Part, &f.Pass, &f.Title, &f.Description, &f.Dismissed, &f.Created, &f.Existing)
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

// Finding returns one defect.
func (s *Store) Finding(id int64) (Finding, error) {
	return scanFinding(s.db.QueryRow(`SELECT `+findingCols+` FROM findings WHERE id = ?`, id))
}

// SourceTicket returns the ticket, cancelled or not, whose reported defect gave ticketID; ErrNotFound if ticketID was
// not created from a defect.
func (s *Store) SourceTicket(ticketID int64) (Ticket, error) {
	return scanTicket(s.db.QueryRow(`SELECT `+ticketCols+` FROM tickets WHERE id = (SELECT f.ticket_id
		FROM finding_tickets ft JOIN findings f ON f.id = ft.finding_id WHERE ft.ticket_id = ?)`, ticketID))
}

// CreateTicketFromFinding is CreatePrioTicket or CreateChildTicketWithMode, according to prio, for a ticket created
// from a reported defect. The defect is checked in the same transaction: nothing is created and ErrNotFound is returned
// if it is not one of the project, ErrFindingDismissed if it was set aside, ErrFindingTaken if it already has a ticket
// which is not cancelled.
func (s *Store) CreateTicketFromFinding(projectID, findingID, parentID int64, prio bool, kind, title, description string,
	autonomous *bool) (Ticket, error) {
	if findingID == 0 {
		return Ticket{}, fmt.Errorf("création du ticket : %w", ErrNotFound)
	}
	return s.createTicket(projectID, parentID, findingID, prio, kind, title, description, autonomous)
}

// hasTicket reports whether the defect has a ticket which is not cancelled, created from it or existing before it.
func hasTicket(tx *sql.Tx, findingID int64) (taken bool, err error) {
	err = tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM finding_tickets ft JOIN tickets t ON t.id = ft.ticket_id
		WHERE ft.finding_id = ? AND t.archived = 0)
		OR EXISTS (SELECT 1 FROM findings f JOIN tickets t ON t.id = f.existing_id
		WHERE f.id = ? AND t.archived = 0)`, findingID, findingID).Scan(&taken)
	return taken, err
}

// checkFindingFree refuses a defect from which no ticket of the project may be created.
func checkFindingFree(tx *sql.Tx, projectID, findingID int64) error {
	var dismissed bool
	err := tx.QueryRow(`SELECT f.dismissed FROM findings f JOIN tickets t ON t.id = f.ticket_id
		WHERE f.id = ? AND t.project_id = ?`, findingID, projectID).Scan(&dismissed)
	if err != nil {
		return mapErr(err)
	}
	if dismissed {
		return ErrFindingDismissed
	}
	taken, err := hasTicket(tx, findingID)
	if err == nil && taken {
		return ErrFindingTaken
	}
	return err
}

// SetFindingDismissed sets aside (on) or restores a defect reported by ticketID. Its links to tickets are kept, so a
// restored defect is as it was. Setting aside a defect which has a ticket that is not cancelled returns ErrFindingTaken.
func (s *Store) SetFindingDismissed(ticketID, findingID int64, on bool) error {
	return s.inTx(func(tx *sql.Tx) error {
		var own bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM findings WHERE id = ? AND ticket_id = ?)`,
			findingID, ticketID).Scan(&own); err != nil {
			return err
		}
		if !own {
			return ErrNotFound
		}
		if on {
			taken, err := hasTicket(tx, findingID)
			if err != nil {
				return err
			}
			if taken {
				return ErrFindingTaken
			}
		}
		_, err := tx.Exec(`UPDATE findings SET dismissed = ? WHERE id = ?`, on, findingID)
		return err
	})
}

// UnlinkFinding removes the existing ticket named for a defect reported by ticketID: the user says it is not about the
// same subject.
func (s *Store) UnlinkFinding(ticketID, findingID int64) error {
	res, err := s.db.Exec(`UPDATE findings SET existing_id = NULL WHERE id = ? AND ticket_id = ?`, findingID, ticketID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return err
		}
		return ErrNotFound
	}
	return nil
}
