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
	// ErrFindingHere: the user chose to have the defect fixed in the ticket which reported it.
	ErrFindingHere = errors.New("ce défaut est déjà traité dans ce ticket")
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
	Here     bool // to be fixed in the ticket which reported it
	Sent     bool // given to a Developer run
}

const findingCols = `id, ticket_id, part, pass, title, description, dismissed,
	COALESCE((SELECT MAX(ticket_id) FROM finding_tickets WHERE finding_id = findings.id), 0),
	COALESCE(existing_id, 0), here, sent_run_id IS NOT NULL`

func scanFinding(row interface{ Scan(...any) error }) (Finding, error) {
	var f Finding
	err := row.Scan(&f.ID, &f.TicketID, &f.Part, &f.Pass, &f.Title, &f.Description, &f.Dismissed, &f.Created, &f.Existing, &f.Here, &f.Sent)
	return f, mapErr(err)
}

// Findings returns the defects reported by a ticket, oldest first.
func (s *Store) Findings(ticketID int64) ([]Finding, error) {
	return queryFindings(s.db.Query(`SELECT `+findingCols+` FROM findings WHERE ticket_id = ? ORDER BY id`, ticketID))
}

// queryFindings reads the defects of a query.
func queryFindings(rows *sql.Rows, err error) ([]Finding, error) {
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
	var dismissed, here bool
	err := tx.QueryRow(`SELECT f.dismissed, f.here FROM findings f JOIN tickets t ON t.id = f.ticket_id
		WHERE f.id = ? AND t.project_id = ?`, findingID, projectID).Scan(&dismissed, &here)
	if err != nil {
		return mapErr(err)
	}
	if dismissed {
		return ErrFindingDismissed
	}
	if here {
		return ErrFindingHere
	}
	taken, err := hasTicket(tx, findingID)
	if err == nil && taken {
		return ErrFindingTaken
	}
	return err
}

// SetFindingDismissed sets aside (on) or restores a defect reported by ticketID. Its links to tickets are kept, so a
// restored defect is as it was. Setting aside a defect which has a ticket that is not cancelled returns ErrFindingTaken,
// one treated here ErrFindingHere.
func (s *Store) SetFindingDismissed(ticketID, findingID int64, on bool) error {
	return s.inTx(func(tx *sql.Tx) error {
		var here bool
		if err := tx.QueryRow(`SELECT here FROM findings WHERE id = ? AND ticket_id = ?`,
			findingID, ticketID).Scan(&here); err != nil {
			return mapErr(err)
		}
		if on {
			if here {
				return ErrFindingHere
			}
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

// TreatFindingHere marks a defect reported by ticketID to be fixed in that ticket, then applies fn to the ticket, all
// in one transaction: an error of fn cancels everything. Nothing is written and fn is not called if the defect is not
// one of the ticket (ErrNotFound), was set aside (ErrFindingDismissed), has a ticket which is not cancelled
// (ErrFindingTaken) or is already treated here (ErrFindingHere). fn must not call the database.
func (s *Store) TreatFindingHere(ticketID, findingID int64, fn func(*Ticket) error) error {
	return s.inTx(func(tx *sql.Tx) error {
		var dismissed, here bool
		if err := tx.QueryRow(`SELECT dismissed, here FROM findings WHERE id = ? AND ticket_id = ?`,
			findingID, ticketID).Scan(&dismissed, &here); err != nil {
			return mapErr(err)
		}
		if dismissed {
			return ErrFindingDismissed
		}
		if here {
			return ErrFindingHere
		}
		taken, err := hasTicket(tx, findingID)
		if err != nil {
			return err
		}
		if taken {
			return ErrFindingTaken
		}
		if _, err := tx.Exec(`UPDATE findings SET here = 1 WHERE id = ?`, findingID); err != nil {
			return err
		}
		_, err = updateTicket(tx, ticketID, fn)
		return err
	})
}

// FindingsToSend returns, oldest first, the defects of a ticket the Developer has still to be given: those treated here
// which no run received, or whose run was followed by no done Developer run, itself included.
func (s *Store) FindingsToSend(ticketID int64) ([]Finding, error) {
	return queryFindings(s.db.Query(`SELECT `+findingCols+` FROM findings WHERE ticket_id = ? AND here = 1
		AND (sent_run_id IS NULL OR NOT EXISTS (SELECT 1 FROM runs r WHERE r.ticket_id = findings.ticket_id
		AND r.agent = 'developpeur' AND r.status = 'done' AND r.id >= findings.sent_run_id))
		ORDER BY id`, ticketID))
}

// MarkFindingsSent records that the run runID received these defects. Only those treated here are marked.
func (s *Store) MarkFindingsSent(runID int64, ids []int64) error {
	return s.inTx(func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.Exec(`UPDATE findings SET sent_run_id = ? WHERE id = ? AND here = 1`, runID, id); err != nil {
				return err
			}
		}
		return nil
	})
}
