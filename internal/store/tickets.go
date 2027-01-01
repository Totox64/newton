package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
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
	Retries    int  // relances automatiques de l'exécution en cours
	Position   int64
	Prio       bool   // PRIO tag: goes before all other tickets, for agents and commands
	Feedback   string // commentaire pour les prochaines exécutions, jusqu'au point d'arrêt suivant
	// FeedbackFrom dit d'où vient Feedback : "spec", "recette", "ci", "conflit" ou "cifiles".
	FeedbackFrom string

	PRNumber int    // pull request du ticket, 0 si aucune
	PRURL    string // adresse de la pull request
	CISince  int64  // secondes Unix de la dernière ouverture ou mise à jour de la PR
	MergedAt int64  // secondes Unix de la fusion, 0 si non fusionné ou inconnue
	CIFix    bool   // le ticket corrige un échec de CI ou un conflit : revue du correctif seul, puis retour à la CI
	FixBase  string // commit sur lequel la CI a échoué : la revue du correctif part de lui
	// ReviewedSHA is the commit the last review pass covered; empty when the next review must cover the whole diff.
	ReviewedSHA string
	// StepsTotal is the number of steps of the first realisation waiting or in progress, 0 once it is done or when
	// unknown. StepsDone counts the steps done by the previous Développeur runs.
	StepsTotal int
	StepsDone  int
	// TestedSHA is the commit the last recette pass covered; empty when the next recette must check every criterion again.
	TestedSHA string
	// HeldAgent is the agent an early conflict with the main branch kept from starting, until the branch is integrated
	// (and, for the Tester, reviewed); empty otherwise. HeldCause is the cause the ticket had before that conflict.
	HeldAgent  string
	HeldCause  string
	CIPending  string // empreinte des fichiers de CI modifiés, en attente d'autorisation
	CIApproved string // empreinte des fichiers de CI modifiés autorisée par l'utilisateur
	PushedSHA  string // dernier commit poussé par Newton sur la branche du ticket
	// CIRerunSHA is the commit that already had its CI rerun; never cleared, so that it gets only one.
	CIRerunSHA string
	// CIRerunChecks are the checks of the rerun still waiting for its outcome, as they were before it; empty otherwise.
	CIRerunChecks CIRerunChecks
	// AutoMergeRefusal is why GitHub refused to merge the pull request by itself; empty when it did not.
	AutoMergeRefusal string
	// PRReady says the CI of the pull request is over and Newton waits for its merge: "", "verte" or "sans ci".
	PRReady string
	// Threads are the discussion threads of the pull request given to the Developer.
	Threads ReviewThreads

	CleanupTries int // essais ratés du nettoyage distant (PR, branche distante) d'un ticket annulé ou terminé
	PortBase     int // premier port de la plage réservée au ticket, 0 si aucune

	// Cause and Motive are what the next run will copy (see CauseFirst and MotiveNormal); empty when not known.
	Cause, Motive string

	// PRTitle : titre de PR proposé par le Développeur (type(scope): description), vide si aucun.
	PRTitle string

	// Origin : ce qui a produit la proposition dont vient le ticket, vide pour un ticket créé par l'utilisateur.
	Origin Origin
	// Capture : nom de la capture jointe à la proposition, vide s'il n'y en a pas.
	Capture string

	// Parent is the parent ticket chosen at creation, 0 if none.
	Parent int64
	// WaitsParent is computed on each read: in the Backlog, with a parent neither done nor cancelled.
	WaitsParent bool
	// FindingsWaiting is computed on each read: a defect to be fixed in this ticket was given to no Developer run yet.
	FindingsWaiting bool
	// OpenQuestions is computed on each read: the questions waiting for an answer, 0 unless the state is "question".
	OpenQuestions int
}

// CIRerunCheck is a failed check Newton asked to run again: its link tells the old run from the new one.
type CIRerunCheck struct {
	Name string `json:"name"`
	Link string `json:"link"`
}

// CIRerunChecks is a list of CIRerunCheck in its stored JSON form, empty for none. A string keeps Ticket comparable.
type CIRerunChecks string

// NewCIRerunChecks encodes a list of checks.
func NewCIRerunChecks(checks []CIRerunCheck) CIRerunChecks {
	if len(checks) == 0 {
		return ""
	}
	b, _ := json.Marshal(checks) // strings only: cannot fail
	return CIRerunChecks(b)
}

// List decodes the checks. The value only comes from NewCIRerunChecks: an unreadable one counts as none.
func (c CIRerunChecks) List() []CIRerunCheck {
	var out []CIRerunCheck
	if json.Unmarshal([]byte(c), &out) != nil {
		return nil
	}
	return out
}

// Editable reports whether the user may still correct the request of t: in the Backlog, not cancelled, and not being
// started. A paused ticket, one waiting for its parent or whose start failed is still editable.
func (t Ticket) Editable() bool {
	return t.Step == "backlog" && !t.Archived && t.State != "running"
}

// ParentCandidates lists, among tickets, those that may become the parent of the existing ticket t: the ones of its
// project that can be a parent, except t and those already waiting for it, directly or through a chain of tickets.
// tickets holds no cancelled ticket: a cancelled one breaks the chain.
func ParentCandidates(t Ticket, tickets []Ticket) []Ticket {
	parents := map[int64]int64{}
	for _, x := range tickets {
		if !x.Archived {
			parents[x.ID] = x.Parent
		}
	}
	waits := func(id int64) bool {
		seen := map[int64]bool{}
		for ; id != 0 && !seen[id]; id = parents[id] {
			if id == t.ID {
				return true
			}
			seen[id] = true
		}
		return false
	}
	var out []Ticket
	for _, x := range tickets {
		if x.ProjectID == t.ProjectID && x.CanBeParent() && !waits(x.ID) {
			out = append(out, x)
		}
	}
	return out
}

// Request is what the user asks of a ticket, as written by EditRequest. Parent is 0 for none.
type Request struct {
	Kind, Title, Description string
	Parent                   int64
}

// EditRequest rewrites the request of an editable ticket, all or nothing. ErrNotEditable or ErrBadParent are returned
// without writing anything; the current parent is always accepted as it is. swap, if not nil, is called last, inside the
// transaction, and its error cancels everything: it must not call the database. The database has a single connection,
// so a Claim happens entirely before (and the edit is refused) or entirely after (and the agent reads the new request).
func (s *Store) EditRequest(id int64, r Request, swap func() error) error {
	return s.inTx(func(tx *sql.Tx) error {
		t, err := scanTicket(tx.QueryRow(`SELECT `+ticketCols+` FROM tickets WHERE id = ?`, id))
		if err != nil {
			return err
		}
		if !t.Editable() {
			return ErrNotEditable
		}
		if r.Parent != 0 && r.Parent != t.Parent {
			tickets, err := queryTickets(tx.Query(`SELECT `+ticketCols+` FROM tickets WHERE project_id = ? AND archived = 0`, t.ProjectID))
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(ParentCandidates(t, tickets), func(c Ticket) bool { return c.ID == r.Parent }) {
				return ErrBadParent
			}
		}
		if _, err := tx.Exec(`UPDATE tickets SET kind = ?, title = ?, description = ? WHERE id = ?`,
			r.Kind, r.Title, r.Description, id); err != nil {
			return err
		}
		if r.Parent != t.Parent {
			if _, err := tx.Exec(`DELETE FROM ticket_parents WHERE ticket_id = ?`, id); err != nil {
				return err
			}
			if r.Parent != 0 {
				if _, err := tx.Exec(`INSERT INTO ticket_parents (ticket_id, parent_id) VALUES (?, ?)`, id, r.Parent); err != nil {
					return err
				}
			}
		}
		if swap != nil {
			return swap()
		}
		return nil
	})
}

// CanBeParent reports whether a new ticket of the same project may wait for t.
func (t Ticket) CanBeParent() bool {
	return !t.Archived && t.Step != "termine" && t.Step != StepPropositions
}

// waitsParent is true for a Backlog ticket whose parent is neither done nor cancelled, in a query on tickets.
const waitsParent = `step = 'backlog' AND EXISTS (SELECT 1 FROM ticket_parents tp JOIN tickets AS parent ON parent.id = tp.parent_id
		WHERE tp.ticket_id = tickets.id AND parent.archived = 0 AND parent.step != 'termine')`

const ticketCols = `id, project_id, kind, title, description, step, state, branch, error,
	agent, autonomous, paused, archived, touches_ui, retries, position, feedback, feedback_from,
	pr_number, pr_url, ci_since, ci_fix, fix_base, ci_pending, ci_approved, pushed_sha, cleanup_tries, port_base, pr_title,
	COALESCE((SELECT origin_audit FROM proposals WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT origin_pass FROM proposals WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT capture FROM proposals WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT at FROM ticket_merges WHERE ticket_id = tickets.id), 0),
	COALESCE((SELECT parent_id FROM ticket_parents WHERE ticket_id = tickets.id), 0),
	` + waitsParent + `,
	EXISTS (SELECT 1 FROM ticket_prios WHERE ticket_id = tickets.id),
	COALESCE((SELECT sha FROM ticket_reviews WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT sha FROM ticket_ci_reruns WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT checks FROM ticket_ci_reruns WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT sha FROM ticket_recettes WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT total FROM ticket_steps WHERE ticket_id = tickets.id), 0),
	COALESCE((SELECT done FROM ticket_steps WHERE ticket_id = tickets.id), 0),
	COALESCE((SELECT cause FROM ticket_launches WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT motive FROM ticket_launches WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT agent FROM ticket_early_conflicts WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT cause FROM ticket_early_conflicts WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT refusal FROM ticket_pulls WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT ready FROM ticket_pulls WHERE ticket_id = tickets.id), ''),
	COALESCE((SELECT threads FROM ticket_pulls WHERE ticket_id = tickets.id), ''),
	EXISTS (SELECT 1 FROM findings WHERE ticket_id = tickets.id AND here = 1 AND sent_run_id IS NULL),
	CASE WHEN state = 'question' THEN (SELECT COUNT(*) FROM questions WHERE ticket_id = tickets.id AND answered_at = ''
		AND run_id = (SELECT run_id FROM questions WHERE ticket_id = tickets.id ORDER BY id DESC LIMIT 1)) ELSE 0 END`

func scanTicket(row interface{ Scan(...any) error }) (Ticket, error) {
	var (
		t    Ticket
		auto sql.NullBool
	)
	err := row.Scan(&t.ID, &t.ProjectID, &t.Kind, &t.Title, &t.Description, &t.Step, &t.State, &t.Branch, &t.Error,
		&t.Agent, &auto, &t.Paused, &t.Archived, &t.TouchesUI, &t.Retries, &t.Position, &t.Feedback, &t.FeedbackFrom,
		&t.PRNumber, &t.PRURL, &t.CISince, &t.CIFix, &t.FixBase, &t.CIPending, &t.CIApproved, &t.PushedSHA, &t.CleanupTries, &t.PortBase, &t.PRTitle, &t.Origin.Audit, &t.Origin.Pass, &t.Capture, &t.MergedAt, &t.Parent, &t.WaitsParent, &t.Prio, &t.ReviewedSHA, &t.CIRerunSHA, &t.CIRerunChecks, &t.TestedSHA, &t.StepsTotal, &t.StepsDone,
		&t.Cause, &t.Motive, &t.HeldAgent, &t.HeldCause, &t.AutoMergeRefusal, &t.PRReady, &t.Threads,
		&t.FindingsWaiting, &t.OpenQuestions)
	if auto.Valid {
		t.Autonomous = &auto.Bool
	}
	return t, mapErr(err)
}

// CreateTicket creates a ticket, last in the Backlog of its project, following the project's autonomous mode.
// kind is "feature" or "bug".
func (s *Store) CreateTicket(projectID int64, kind, title, description string) (Ticket, error) {
	return s.CreateTicketWithMode(projectID, kind, title, description, nil)
}

// CreateTicketWithMode is CreateTicket with the ticket's own autonomous mode; nil follows the project.
func (s *Store) CreateTicketWithMode(projectID int64, kind, title, description string, autonomous *bool) (Ticket, error) {
	return s.CreateChildTicketWithMode(projectID, 0, kind, title, description, autonomous)
}

// CreateChildTicket is CreateTicket with a parent ticket, 0 for none. The parent is checked in the same transaction:
// if it cannot be one (see CanBeParent) or belongs to another project, nothing is created and ErrBadParent is returned.
func (s *Store) CreateChildTicket(projectID, parentID int64, kind, title, description string) (Ticket, error) {
	return s.CreateChildTicketWithMode(projectID, parentID, kind, title, description, nil)
}

// CreateChildTicketWithMode is CreateChildTicket with the ticket's own autonomous mode; nil follows the project. The
// mode is written by the same insert as the ticket, so no agent can ever see the ticket with another one.
func (s *Store) CreateChildTicketWithMode(projectID, parentID int64, kind, title, description string, autonomous *bool) (Ticket, error) {
	return s.createTicket(projectID, parentID, 0, false, kind, title, description, autonomous)
}

// CreatePrioTicket is CreateChildTicketWithMode for a PRIO ticket: the tag is written with the ticket, which therefore
// can never start without it.
func (s *Store) CreatePrioTicket(projectID, parentID int64, kind, title, description string, autonomous *bool) (Ticket, error) {
	return s.createTicket(projectID, parentID, 0, true, kind, title, description, autonomous)
}

// createTicket creates the ticket and its links. parentID and findingID, the defect it comes from, are 0 for none.
func (s *Store) createTicket(projectID, parentID, findingID int64, prio bool, kind, title, description string, autonomous *bool) (Ticket, error) {
	var auto any
	if autonomous != nil {
		auto = *autonomous
	}
	var id int64
	err := s.inTx(func(tx *sql.Tx) error {
		if findingID != 0 {
			if err := checkFindingFree(tx, projectID, findingID); err != nil {
				return err
			}
		}
		if parentID != 0 {
			parent, err := scanTicket(tx.QueryRow(`SELECT `+ticketCols+` FROM tickets WHERE id = ?`, parentID))
			if errors.Is(err, ErrNotFound) || (err == nil && (parent.ProjectID != projectID || !parent.CanBeParent())) {
				return ErrBadParent
			}
			if err != nil {
				return err
			}
		}
		res, err := tx.Exec(`INSERT INTO tickets (project_id, kind, title, description, autonomous, created_at, position)
			VALUES (?, ?, ?, ?, ?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM tickets WHERE project_id = ?))`,
			projectID, kind, title, description, auto, now(), projectID)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		if findingID != 0 {
			if _, err = tx.Exec(`INSERT INTO finding_tickets (ticket_id, finding_id) VALUES (?, ?)`, id, findingID); err != nil {
				return err
			}
		}
		if parentID != 0 {
			if _, err = tx.Exec(`INSERT INTO ticket_parents (ticket_id, parent_id) VALUES (?, ?)`, id, parentID); err != nil {
				return err
			}
		}
		if prio {
			_, err = tx.Exec(`INSERT INTO ticket_prios (ticket_id) VALUES (?)`, id)
		}
		return err
	})
	if err != nil {
		return Ticket{}, fmt.Errorf("création du ticket : %w", mapErr(err))
	}
	return s.Ticket(id)
}

// Ticket renvoie un ticket.
func (s *Store) Ticket(id int64) (Ticket, error) {
	return scanTicket(s.db.QueryRow(`SELECT `+ticketCols+` FROM tickets WHERE id = ?`, id))
}

func (s *Store) tickets(query string, args ...any) ([]Ticket, error) {
	return queryTickets(s.db.Query(query, args...))
}

// queryTickets reads the tickets of a query, from the database or a transaction.
func queryTickets(rows *sql.Rows, err error) ([]Ticket, error) {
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

// ArchivedWithBranch liste les tickets annulés dont l'espace de travail n'a pas encore été nettoyé.
func (s *Store) ArchivedWithBranch() ([]Ticket, error) {
	return s.tickets(`SELECT ` + ticketCols + ` FROM tickets WHERE archived = 1 AND branch != '' ORDER BY id`)
}

// InIntegration liste les tickets non annulés à l'étape d'intégration.
func (s *Store) InIntegration() ([]Ticket, error) {
	return s.tickets(`SELECT ` + ticketCols + ` FROM tickets WHERE archived = 0 AND step = 'integration' ORDER BY id`)
}

// PortsInUse rend les premiers ports des plages tenues par les tickets ni annulés ni terminés.
func (s *Store) PortsInUse() (map[int]bool, error) {
	rows, err := s.db.Query(`SELECT port_base FROM tickets WHERE archived = 0 AND step != 'termine' AND port_base != 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]bool{}
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out[p] = true
	}
	return out, rows.Err()
}

// Claim passe le ticket à l'état "running" si son état courant est dans from. A Backlog ticket waiting for its parent
// is refused: the parent may have been given after the caller read the ticket.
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
	res, err := s.db.Exec(`UPDATE tickets SET state = 'running', error = '' WHERE id = ? AND archived = 0 AND state IN (`+marks+`)
		AND NOT (`+waitsParent+`)`, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// UpdateTicket relit le ticket, applique fn et enregistre le résultat, dans une transaction.
// fn ne peut pas changer l'identité du ticket (projet, type, titre, description, origine).
// fn ne doit pas appeler la base : la transaction tient la seule connexion.
func (s *Store) UpdateTicket(id int64, fn func(*Ticket)) (Ticket, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()
	t, err := updateTicket(tx, id, func(t *Ticket) error { fn(t); return nil })
	if err != nil {
		return Ticket{}, err
	}
	return t, tx.Commit()
}

// updateTicket is UpdateTicket inside the caller's transaction. An error of fn is returned before anything is written.
func updateTicket(tx *sql.Tx, id int64, fn func(*Ticket) error) (Ticket, error) {
	t, err := scanTicket(tx.QueryRow(`SELECT `+ticketCols+` FROM tickets WHERE id = ?`, id))
	if err != nil {
		return Ticket{}, err
	}
	frozen := t
	if err := fn(&t); err != nil {
		return Ticket{}, err
	}
	t.ID, t.ProjectID, t.Kind, t.Title, t.Description = frozen.ID, frozen.ProjectID, frozen.Kind, frozen.Title, frozen.Description
	t.Origin, t.Capture, t.Parent = frozen.Origin, frozen.Capture, frozen.Parent
	t.WaitsParent, t.FindingsWaiting, t.OpenQuestions = frozen.WaitsParent, frozen.FindingsWaiting, frozen.OpenQuestions
	var auto any
	if t.Autonomous != nil {
		auto = *t.Autonomous
	}
	if _, err := tx.Exec(`UPDATE tickets SET step = ?, state = ?, branch = ?, error = ?, agent = ?, autonomous = ?,
		paused = ?, archived = ?, touches_ui = ?, retries = ?, position = ?, feedback = ?, feedback_from = ?,
		pr_number = ?, pr_url = ?, ci_since = ?, ci_fix = ?, fix_base = ?,
		ci_pending = ?, ci_approved = ?, pushed_sha = ?, cleanup_tries = ?, port_base = ?, pr_title = ? WHERE id = ?`,
		t.Step, t.State, t.Branch, t.Error, t.Agent, auto,
		t.Paused, t.Archived, t.TouchesUI, t.Retries, t.Position, t.Feedback, t.FeedbackFrom,
		t.PRNumber, t.PRURL, t.CISince, t.CIFix, t.FixBase,
		t.CIPending, t.CIApproved, t.PushedSHA, t.CleanupTries, t.PortBase, t.PRTitle, id); err != nil {
		return Ticket{}, err
	}
	if t.MergedAt != frozen.MergedAt {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO ticket_merges (ticket_id, at) VALUES (?, ?)`, id, t.MergedAt); err != nil {
			return Ticket{}, err
		}
	}
	if t.ReviewedSHA != frozen.ReviewedSHA {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO ticket_reviews (ticket_id, sha) VALUES (?, ?)`, id, t.ReviewedSHA); err != nil {
			return Ticket{}, err
		}
	}
	if t.StepsTotal != frozen.StepsTotal || t.StepsDone != frozen.StepsDone {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO ticket_steps (ticket_id, total, done) VALUES (?, ?, ?)`,
			id, t.StepsTotal, t.StepsDone); err != nil {
			return Ticket{}, err
		}
	}
	if t.CIRerunSHA != frozen.CIRerunSHA || t.CIRerunChecks != frozen.CIRerunChecks {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO ticket_ci_reruns (ticket_id, sha, checks) VALUES (?, ?, ?)`, id, t.CIRerunSHA, t.CIRerunChecks); err != nil {
			return Ticket{}, err
		}
	}
	if t.TestedSHA != frozen.TestedSHA {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO ticket_recettes (ticket_id, sha) VALUES (?, ?)`, id, t.TestedSHA); err != nil {
			return Ticket{}, err
		}
	}
	if t.Cause != frozen.Cause || t.Motive != frozen.Motive {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO ticket_launches (ticket_id, cause, motive) VALUES (?, ?, ?)`,
			id, t.Cause, t.Motive); err != nil {
			return Ticket{}, err
		}
	}
	if t.HeldAgent != frozen.HeldAgent || t.HeldCause != frozen.HeldCause {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO ticket_early_conflicts (ticket_id, agent, cause) VALUES (?, ?, ?)`,
			id, t.HeldAgent, t.HeldCause); err != nil {
			return Ticket{}, err
		}
	}
	if t.AutoMergeRefusal != frozen.AutoMergeRefusal || t.PRReady != frozen.PRReady || t.Threads != frozen.Threads {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO ticket_pulls (ticket_id, refusal, ready, threads) VALUES (?, ?, ?, ?)`,
			id, t.AutoMergeRefusal, t.PRReady, t.Threads); err != nil {
			return Ticket{}, err
		}
	}
	if t.Prio != frozen.Prio {
		query := `DELETE FROM ticket_prios WHERE ticket_id = ?`
		if t.Prio {
			query = `INSERT INTO ticket_prios (ticket_id) VALUES (?)`
		}
		if _, err := tx.Exec(query, id); err != nil {
			return Ticket{}, err
		}
	}
	return t, nil
}

// MoveFirst place le ticket en tête des tickets de son projet.
func (s *Store) MoveFirst(ticketID int64) error {
	_, err := s.db.Exec(`UPDATE tickets SET position =
		(SELECT COALESCE(MIN(position), 0) - 1 FROM tickets WHERE project_id = (SELECT project_id FROM tickets WHERE id = ?))
		WHERE id = ?`, ticketID, ticketID)
	return err
}

// archivePass copies the current pass of a part, if any, to section_passes, keeping its number.
const archivePass = `INSERT INTO section_passes (ticket_id, part, number, content, written_at)
	SELECT s.ticket_id, s.part,
		1 + (SELECT COUNT(*) FROM section_passes p WHERE p.ticket_id = s.ticket_id AND p.part = s.part),
		s.content, s.updated_at
	FROM sections s WHERE s.ticket_id = ? AND s.part = ?`

// MoveBefore places the ticket just before the ticket beforeID in the column step of its project, or at the bottom
// of that column when beforeID is 0. The relative order of all other tickets is kept: the tickets of the project from
// the target position on are shifted by one (positions are unique within a project). It returns false, writing nothing,
// when the move is refused: ticket archived or no longer at this step, done column (sorted by merge date), or target
// archived, of another project or of another step.
func (s *Store) MoveBefore(id, beforeID int64, step string) (bool, error) {
	if step == "termine" {
		return false, nil
	}
	var done bool
	err := s.inTx(func(tx *sql.Tx) error {
		// column reads the project and the position of a ticket of the column, false if it is not in it.
		column := func(ticket int64) (project, position int64, ok bool, err error) {
			err = tx.QueryRow(`SELECT project_id, position FROM tickets WHERE id = ? AND archived = 0 AND step = ?`,
				ticket, step).Scan(&project, &position)
			if errors.Is(err, sql.ErrNoRows) {
				return 0, 0, false, nil
			}
			return project, position, err == nil, err
		}
		project, _, ok, err := column(id)
		if !ok {
			return err
		}
		var target int64
		if beforeID != 0 {
			other, position, ok, err := column(beforeID)
			if !ok || other != project {
				return err
			}
			target = position
		} else {
			var last sql.NullInt64
			if err := tx.QueryRow(`SELECT MAX(position) FROM tickets WHERE project_id = ? AND step = ? AND archived = 0 AND id != ?`,
				project, step, id).Scan(&last); err != nil {
				return err
			}
			if !last.Valid { // alone in its column
				done = true
				return nil
			}
			target = last.Int64 + 1
		}
		done = true
		if beforeID == id {
			return nil
		}
		if _, err := tx.Exec(`UPDATE tickets SET position = position + 1 WHERE project_id = ? AND position >= ? AND id != ?`,
			project, target, id); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE tickets SET position = ? WHERE id = ?`, target, id)
		return err
	})
	return done && err == nil, err
}

// upsertSection writes the current pass of a part.
const upsertSection = `INSERT INTO sections (ticket_id, part, content, updated_at) VALUES (?, ?, ?, ?)
	ON CONFLICT (ticket_id, part) DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`

// ReplaceSection writes a part of the sheet over its current pass, which is not archived.
func (s *Store) ReplaceSection(ticketID int64, part, content string) error {
	return s.PutPart(ticketID, part, content, true, nil)
}

// PutSection écrit ou remplace une partie de la fiche. The replaced pass is archived.
func (s *Store) PutSection(ticketID int64, part, content string) error {
	return s.PutPart(ticketID, part, content, false, nil)
}

// PutPart writes a part of the sheet with the defects its agent reported outside the ticket, in a single
// transaction: the current pass is archived first, unless replace is set. Only the title, the description and the
// existing ticket of the findings are read; they are recorded with the number of the pass written. An existing ticket is
// kept only if it is another ticket of the same project, neither cancelled nor done; the defect is recorded anyway.
func (s *Store) PutPart(ticketID int64, part, content string, replace bool, findings []Finding) error {
	err := s.inTx(func(tx *sql.Tx) error {
		if !replace {
			if _, err := tx.Exec(archivePass, ticketID, part); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(upsertSection, ticketID, part, content, now()); err != nil {
			return err
		}
		for _, f := range findings {
			if _, err := tx.Exec(`INSERT INTO findings (ticket_id, part, pass, title, description, created_at, existing_id)
				VALUES (?, ?, 1 + (SELECT COUNT(*) FROM section_passes WHERE ticket_id = ? AND part = ?), ?, ?, ?,
				(SELECT e.id FROM tickets e JOIN tickets own ON own.project_id = e.project_id
				WHERE e.id = ? AND own.id = ? AND e.id != own.id AND e.archived = 0 AND e.step != 'termine'))`,
				ticketID, part, ticketID, part, f.Title, f.Description, now(), f.Existing, ticketID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("écriture de la partie %q : %w", part, err)
	}
	return nil
}

// afterArchive archives the current pass of a part and runs query, in a single transaction.
func (s *Store) afterArchive(ticketID int64, part, query string, args ...any) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(archivePass, ticketID, part); err != nil {
		return err
	}
	if _, err := tx.Exec(query, args...); err != nil {
		return err
	}
	return tx.Commit()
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

// DeleteSections efface des parties de la fiche. Their passes are kept.
func (s *Store) DeleteSections(ticketID int64, parts ...string) error {
	for _, part := range parts {
		if err := s.afterArchive(ticketID, part, `DELETE FROM sections WHERE ticket_id = ? AND part = ?`, ticketID, part); err != nil {
			return err
		}
	}
	return nil
}

// Pass is one successful writing of a part of the sheet.
type Pass struct {
	Number  int
	Content string
	At      time.Time
	Current bool // false for every pass of an erased part, which has to be redone
}

// Passes returns every pass of each written or erased part, oldest first.
func (s *Store) Passes(ticketID int64) (map[string][]Pass, error) {
	// The current pass is numbered 0 here: its number follows from the archived ones, which come first.
	rows, err := s.db.Query(`SELECT part, number, content, written_at, 0 AS current FROM section_passes WHERE ticket_id = ?
		UNION ALL SELECT part, 0, content, updated_at, 1 FROM sections WHERE ticket_id = ?
		ORDER BY current, part, number`, ticketID, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Pass{}
	for rows.Next() {
		var part, at string
		var p Pass
		if err := rows.Scan(&part, &p.Number, &p.Content, &at, &p.Current); err != nil {
			return nil, err
		}
		if p.Current {
			p.Number = len(out[part]) + 1
		}
		if p.At, err = time.Parse(time.RFC3339, at); err != nil {
			return nil, fmt.Errorf("date de la passe %d de la partie %q : %w", p.Number, part, err)
		}
		out[part] = append(out[part], p)
	}
	return out, rows.Err()
}
