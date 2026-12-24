package store

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
)

// Passes d'un audit, dans l'ordre où elles sont jouées.
const (
	PassFiabilite = "fiabilite"
	PassUsage     = "usage"
	PassTokens    = "tokens"
	PassErgonomie = "ergonomie"
	// PassSelection is the step after the passes. It is not one of AuditPasses.
	PassSelection = "selection"
)

// AuditPasses liste les passes dans l'ordre.
var AuditPasses = []string{PassFiabilite, PassUsage, PassTokens, PassErgonomie}

// PassName rend le nom affiché d'une passe.
func PassName(pass string) string {
	switch pass {
	case PassFiabilite:
		return "fiabilité"
	case PassSelection:
		return "sélection"
	}
	return pass
}

// États d'un audit. Il est ouvert en attente (une passe doit partir), en cours ou arrêté.
const (
	AuditIdle      = "idle"
	AuditRunning   = "running"
	AuditFailed    = "failed"
	AuditDone      = "done"
	AuditAbandoned = "abandoned"
)

// Audit est un audit d'un projet : sa passe courante (la dernière jouée une fois clos) et ses compteurs.
type Audit struct {
	ID, ProjectID      int64
	Auto               bool
	State, Pass, Error string
	Tries              int // relances déjà faites de la passe courante
	Created, Discarded int // propositions créées et écartées
	StartedAt, EndedAt time.Time
	WithSelection      bool // false for audits closed before the selection step existed
	SelectionOnly      bool // a selection on the reserve alone: no pass, not an audit for the automatic delay
}

// Open dit si l'audit interdit d'en lancer un autre.
func (a Audit) Open() bool {
	return a.State == AuditIdle || a.State == AuditRunning || a.State == AuditFailed
}

// Candidate is a subject found by a pass, neither created nor discarded yet.
type Candidate struct {
	ID, Audit                int64
	Pass                     string // pass that found it
	Kind, Title, Description string
	Capture                  []byte // PNG of an ergonomics candidate; not read back by Candidates
}

// AuditRun dit de quel audit et de quelle passe vient une exécution.
type AuditRun struct {
	Audit         int64
	Pass          string
	SelectionOnly bool
}

const auditCols = `id, project_id, auto, state, pass, error, tries, created, discarded, started_at, ended_at, with_selection, selection_only`

const openAudit = `state IN ('idle','running','failed')`

func scanAudit(row interface{ Scan(...any) error }) (Audit, error) {
	var a Audit
	var started, ended int64
	err := row.Scan(&a.ID, &a.ProjectID, &a.Auto, &a.State, &a.Pass, &a.Error, &a.Tries, &a.Created, &a.Discarded, &started, &ended, &a.WithSelection, &a.SelectionOnly)
	a.StartedAt = time.Unix(0, started)
	if ended != 0 {
		a.EndedAt = time.Unix(0, ended)
	}
	return a, mapErr(err)
}

// CreateAudit crée un audit, sauf s'il y en a déjà un d'ouvert sur l'instance : ok est alors faux. Une seule
// requête : deux appels simultanés ne peuvent pas réussir tous les deux.
func (s *Store) CreateAudit(projectID int64, auto bool, at time.Time) (a Audit, ok bool, err error) {
	res, err := s.db.Exec(`INSERT INTO audits (project_id, auto, started_at)
		SELECT ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM audits WHERE `+openAudit+`)`, projectID, auto, at.UnixNano())
	if ok, err = changedOne(res, err); err != nil || !ok {
		return Audit{}, false, mapErr(err)
	}
	id, _ := res.LastInsertId()
	a, err = s.Audit(id)
	return a, err == nil, err
}

// CreateSelection creates a selection on the reserve alone: a row of audits already at the selection step. ok is false
// if an audit is open on the instance or if the project has no candidate. A single query: two concurrent calls cannot
// both succeed.
func (s *Store) CreateSelection(projectID int64, at time.Time) (a Audit, ok bool, err error) {
	res, err := s.db.Exec(`INSERT INTO audits (project_id, auto, pass, selection_only, started_at)
		SELECT ?, 0, ?, 1, ? WHERE NOT EXISTS (SELECT 1 FROM audits WHERE `+openAudit+`)
		AND EXISTS (SELECT 1 FROM audit_candidates c JOIN audits a ON a.id = c.audit_id WHERE a.project_id = ?)`,
		projectID, PassSelection, at.UnixNano(), projectID)
	if ok, err = changedOne(res, err); err != nil || !ok {
		return Audit{}, false, mapErr(err)
	}
	id, _ := res.LastInsertId()
	a, err = s.Audit(id)
	return a, err == nil, err
}

// Audit renvoie un audit.
func (s *Store) Audit(id int64) (Audit, error) {
	return scanAudit(s.db.QueryRow(`SELECT `+auditCols+` FROM audits WHERE id = ?`, id))
}

func (s *Store) findAudit(where string, args ...any) (Audit, bool, error) {
	a, err := scanAudit(s.db.QueryRow(`SELECT `+auditCols+` FROM audits WHERE `+where+` ORDER BY id DESC LIMIT 1`, args...))
	if errors.Is(err, ErrNotFound) {
		return Audit{}, false, nil
	}
	return a, err == nil, err
}

// OpenAudit renvoie l'audit ouvert de l'instance, s'il y en a un.
func (s *Store) OpenAudit() (Audit, bool, error) { return s.findAudit(openAudit) }

// LastAudit renvoie le dernier audit d'un projet, s'il y en a un.
func (s *Store) LastAudit(projectID int64) (Audit, bool, error) {
	return s.findAudit(`project_id = ?`, projectID)
}

// LastFullAudit returns the last audit of a project that played its passes, ignoring selections alone.
func (s *Store) LastFullAudit(projectID int64) (Audit, bool, error) {
	return s.findAudit(`project_id = ? AND selection_only = 0`, projectID)
}

// ReserveCount counts the candidates of a project.
func (s *Store) ReserveCount(projectID int64) (n int, err error) {
	err = s.db.QueryRow(`SELECT COUNT(*) FROM audit_candidates c JOIN audits a ON a.id = c.audit_id
		WHERE a.project_id = ?`, projectID).Scan(&n)
	return n, err
}

// ClaimAudit réserve la passe en attente.
func (s *Store) ClaimAudit(id int64) (bool, error) {
	return changedOne(s.db.Exec(`UPDATE audits SET state = 'running' WHERE id = ? AND state = 'idle'`, id))
}

// ReleaseAudit remet en attente une passe coupée (arrêt de Newton, quota) : ni échec ni relance.
func (s *Store) ReleaseAudit(id int64) error {
	_, err := s.db.Exec(`UPDATE audits SET state = 'idle' WHERE id = ? AND state = 'running'`, id)
	return err
}

// FinishPass keeps the candidates of a successful pass and moves the audit forward, in a single transaction: a crash
// leaves no duplicate. After the last pass the audit goes to the selection if its project has any candidate, new or in
// reserve, and is closed otherwise.
func (s *Store) FinishPass(id int64, candidates []Candidate, at time.Time) error {
	return s.inTx(func(tx *sql.Tx) error {
		a, err := scanAudit(tx.QueryRow(`SELECT `+auditCols+` FROM audits WHERE id = ?`, id))
		if err != nil {
			return err
		}
		current := slices.Index(AuditPasses, a.Pass)
		if a.State != AuditRunning || current < 0 {
			return fmt.Errorf("la passe de l'audit %d n'est pas en cours", id)
		}
		for _, c := range candidates {
			if _, err := tx.Exec(`INSERT INTO audit_candidates (audit_id, pass, kind, title, description, capture)
				VALUES (?, ?, ?, ?, ?, ?)`, id, a.Pass, c.Kind, c.Title, c.Description, c.Capture); err != nil {
				return err
			}
		}
		state, pass, ended := AuditIdle, PassSelection, int64(0)
		if current+1 < len(AuditPasses) {
			pass = AuditPasses[current+1]
		} else {
			var some bool
			if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM audit_candidates c JOIN audits a ON a.id = c.audit_id
				WHERE a.project_id = ?)`, a.ProjectID).Scan(&some); err != nil {
				return err
			}
			if !some {
				state, pass, ended = AuditDone, a.Pass, at.UnixNano()
			}
		}
		_, err = tx.Exec(`UPDATE audits SET state = ?, pass = ?, tries = 0, error = '', ended_at = ? WHERE id = ?`,
			state, pass, ended, id)
		return err
	})
}

// FinishSelection creates the proposals of the selected candidates, in that order, removes them and the discarded
// ones, and closes the audit, in a single transaction: a crash leaves no duplicate. The origin of a proposal is that of
// its candidate. place stores the capture of a created proposal; its error cancels everything.
func (s *Store) FinishSelection(id int64, selected, discarded []int64, place func(ticketID int64, png []byte) error, at time.Time) error {
	return s.inTx(func(tx *sql.Tx) error {
		a, err := scanAudit(tx.QueryRow(`SELECT `+auditCols+` FROM audits WHERE id = ?`, id))
		if err != nil {
			return err
		}
		if a.State != AuditRunning || a.Pass != PassSelection {
			return fmt.Errorf("la sélection de l'audit %d n'est pas en cours", id)
		}
		// take reads a candidate of the project and removes it.
		take := func(candidate int64) (c Candidate, err error) {
			err = tx.QueryRow(`DELETE FROM audit_candidates
				WHERE id = ? AND audit_id IN (SELECT id FROM audits WHERE project_id = ?)
				RETURNING audit_id, pass, kind, title, description, capture`, candidate, a.ProjectID).
				Scan(&c.Audit, &c.Pass, &c.Kind, &c.Title, &c.Description, &c.Capture)
			if err != nil {
				return c, fmt.Errorf("candidat %d : %w", candidate, mapErr(err))
			}
			return c, nil
		}
		for _, candidate := range selected {
			c, err := take(candidate)
			if err != nil {
				return err
			}
			origin := Origin{Audit: strconv.FormatInt(c.Audit, 10), Pass: PassName(c.Pass)}
			ticket, err := insertProposal(tx, a.ProjectID, c.Kind, c.Title, c.Description, origin)
			if err != nil {
				return err
			}
			if c.Capture == nil {
				continue
			}
			if _, err := tx.Exec(`UPDATE proposals SET capture = ? WHERE ticket_id = ?`, CaptureName, ticket); err != nil {
				return err
			}
			if err := place(ticket, c.Capture); err != nil {
				return fmt.Errorf("capture de la proposition « %s » : %w", c.Title, err)
			}
		}
		for _, candidate := range discarded {
			if _, err := take(candidate); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`UPDATE audits SET state = 'done', tries = 0, error = '', created = created + ?,
			discarded = discarded + ?, ended_at = ? WHERE id = ?`, len(selected), len(discarded), at.UnixNano(), id)
		return err
	})
}

// FailPass note l'échec de la passe en cours : avec retry elle attend sa relance, sinon l'audit est arrêté.
func (s *Store) FailPass(id int64, msg string, retry bool, at time.Time) error {
	query := `UPDATE audits SET state = 'failed', error = ?, ended_at = ? WHERE id = ? AND state = 'running'`
	args := []any{msg, at.UnixNano(), id}
	if retry {
		query = `UPDATE audits SET state = 'idle', tries = tries + 1, error = ? WHERE id = ? AND state = 'running'`
		args = []any{msg, id}
	}
	_, err := s.db.Exec(query, args...)
	return err
}

// RetryAudit remet en attente la passe en échec d'un audit arrêté, avec ses relances à zéro.
func (s *Store) RetryAudit(id int64) (bool, error) {
	return changedOne(s.db.Exec(`UPDATE audits SET state = 'idle', tries = 0, error = '', ended_at = 0 WHERE id = ? AND state = 'failed'`, id))
}

// AbandonAudit clôt un audit arrêté.
func (s *Store) AbandonAudit(id int64, at time.Time) (bool, error) {
	return changedOne(s.db.Exec(`UPDATE audits SET state = 'abandoned', ended_at = ? WHERE id = ? AND state = 'failed'`, at.UnixNano(), id))
}

// AddAuditRun relie une exécution à sa passe.
func (s *Store) AddAuditRun(auditID, runID int64, pass string) error {
	_, err := s.db.Exec(`INSERT INTO audit_runs (run_id, audit_id, pass) VALUES (?, ?, ?)`, runID, auditID, pass)
	return mapErr(err)
}

// AuditRuns donne, pour chaque exécution d'audit d'un projet, son audit et sa passe.
func (s *Store) AuditRuns(projectID int64) (map[int64]AuditRun, error) {
	rows, err := s.db.Query(`SELECT ar.run_id, ar.audit_id, ar.pass, a.selection_only FROM audit_runs ar JOIN audits a ON a.id = ar.audit_id
		WHERE a.project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]AuditRun{}
	for rows.Next() {
		var id int64
		var r AuditRun
		if err := rows.Scan(&id, &r.Audit, &r.Pass, &r.SelectionOnly); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

// Candidates lists the candidates of a project, oldest first, without their captures.
func (s *Store) Candidates(projectID int64) ([]Candidate, error) {
	rows, err := s.db.Query(`SELECT c.id, c.audit_id, c.pass, c.kind, c.title, c.description FROM audit_candidates c
		JOIN audits a ON a.id = c.audit_id WHERE a.project_id = ? ORDER BY c.id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.ID, &c.Audit, &c.Pass, &c.Kind, &c.Title, &c.Description); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CandidateCounts counts the candidates found by an audit, and those left in reserve by the other audits of its
// project.
func (s *Store) CandidateCounts(auditID int64) (found, reserved int, err error) {
	err = s.db.QueryRow(`SELECT COUNT(*) FILTER (WHERE c.audit_id = ?), COUNT(*) FILTER (WHERE c.audit_id != ?)
		FROM audit_candidates c JOIN audits a ON a.id = c.audit_id
		WHERE a.project_id = (SELECT project_id FROM audits WHERE id = ?)`, auditID, auditID, auditID).Scan(&found, &reserved)
	return found, reserved, err
}
