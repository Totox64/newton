package store

import (
	"cmp"
	"database/sql"
	"errors"
	"time"

	"newton/internal/runner"
)

// Kinds of an incomplete cost, "" meaning the cost is known.
const (
	CostUnknown = runner.CostUnknown
	CostMinimum = runner.CostMinimum
)

// Run est une exécution d'agent sur un ticket.
type Run struct {
	ID, TicketID, SubscriptionID                                                int64
	ProjectID                                                                   int64 // TicketID vaut 0 pour une exécution de projet (Éclaireur)
	Agent, Model, SessionID, Status, Error                                      string
	Verdict                                                                     string // Relecteur et Testeur : "ok" ou "retour"
	DurationMS, InputTokens, OutputTokens, CacheReadTokens, CacheCreationTokens int64
	CostUSD                                                                     float64
	CostKind                                                                    string    // "", CostUnknown or CostMinimum
	OOMKills                                                                    int       // processus tués par le plafond mémoire
	StartedAt, EndedAt                                                          time.Time // EndedAt est nul tant que l'exécution tourne

	// Cause and Motive are set when the run starts and never change.
	Cause, Motive string
}

// RunOutcome est ce qu'une exécution terminée rapporte.
type RunOutcome struct {
	SessionID, Error, Verdict                                                   string
	DurationMS, InputTokens, OutputTokens, CacheReadTokens, CacheCreationTokens int64
	CostUSD                                                                     float64 // coût propre de l'exécution
	SessionCostUSD                                                              float64 // cumul de la session rendu par le CLI, 0 si inconnu
	CostKind                                                                    string  // how far CostUSD can be trusted
	OOMKills                                                                    int
}

const runCols = `id, COALESCE(ticket_id, 0), project_id, subscription_id, agent, model, session_id, status, error,
	duration_ms, input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens, cost_usd, started_at, ended_at, verdict, oom_kills,
	COALESCE((SELECT kind FROM partial_costs WHERE run_id = runs.id), ''),
	COALESCE((SELECT cause FROM run_launches WHERE run_id = runs.id), '` + CauseUnknown + `'),
	COALESCE((SELECT motive FROM run_launches WHERE run_id = runs.id), '` + MotiveUnknown + `')`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var started, ended string
	err := row.Scan(&r.ID, &r.TicketID, &r.ProjectID, &r.SubscriptionID, &r.Agent, &r.Model, &r.SessionID, &r.Status, &r.Error,
		&r.DurationMS, &r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.CostUSD,
		&started, &ended, &r.Verdict, &r.OOMKills, &r.CostKind, &r.Cause, &r.Motive)
	// Une date illisible reste nulle : elle ne doit pas empêcher de lire l'exécution.
	r.StartedAt, _ = time.Parse(time.RFC3339, started)
	r.EndedAt, _ = time.Parse(time.RFC3339, ended)
	return r, mapErr(err)
}

// StartRun enregistre une exécution qui démarre. It copies the cause and the motive of the ticket.
func (s *Store) StartRun(ticketID, subscriptionID int64, agent, model string) (Run, error) {
	return s.startRun(func(tx *sql.Tx) (sql.Result, error) {
		return tx.Exec(`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at)
			VALUES (?, (SELECT project_id FROM tickets WHERE id = ?), ?, ?, ?, 'running', ?)`, ticketID, ticketID, subscriptionID, agent, model, now())
	}, func(tx *sql.Tx, runID int64) error {
		var cause, motive string
		if err := tx.QueryRow(`SELECT COALESCE(MAX(cause), ''), COALESCE(MAX(motive), '') FROM ticket_launches WHERE ticket_id = ?`,
			ticketID).Scan(&cause, &motive); err != nil {
			return err
		}
		return addLaunch(tx, runID, cmp.Or(cause, CauseUnknown), cmp.Or(motive, MotiveUnknown))
	})
}

// StartProjectRun enregistre une exécution rattachée à un projet et à aucun ticket (Éclaireur).
func (s *Store) StartProjectRun(projectID, subscriptionID int64, agent, model string) (Run, error) {
	return s.startRun(func(tx *sql.Tx) (sql.Result, error) {
		return tx.Exec(`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at)
			VALUES (NULL, ?, ?, ?, ?, 'running', ?)`, projectID, subscriptionID, agent, model, now())
	}, func(tx *sql.Tx, runID int64) error {
		motive, err := projectMotive(tx, projectID, runID, agent)
		if err != nil {
			return err
		}
		return addLaunch(tx, runID, CauseNoTicket, motive)
	})
}

// projectMotive is the motive of a run of a project, from how the previous run of the same agent ended. The run of an
// abandoned audit does not count.
func projectMotive(tx *sql.Tx, projectID, runID int64, agent string) (string, error) {
	var status string
	err := tx.QueryRow(`SELECT CASE WHEN EXISTS (SELECT 1 FROM audit_runs ar JOIN audits a ON a.id = ar.audit_id
			WHERE ar.run_id = runs.id AND a.state = 'abandoned') THEN '' ELSE status END
		FROM runs WHERE ticket_id IS NULL AND project_id = ? AND agent = ? AND id < ? ORDER BY id DESC LIMIT 1`,
		projectID, agent, runID).Scan(&status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	switch status {
	case "failed":
		return MotiveRetry, nil
	case "quota", "interrupted":
		return MotiveResume, nil
	}
	return MotiveNormal, nil
}

// startRun inserts a run and what launched it in a single transaction.
func (s *Store) startRun(insert func(*sql.Tx) (sql.Result, error), launch func(*sql.Tx, int64) error) (Run, error) {
	var id int64
	err := s.inTx(func(tx *sql.Tx) error {
		res, err := insert(tx)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		return launch(tx, id)
	})
	if err != nil {
		return Run{}, mapErr(err)
	}
	return s.Run(id)
}

func addLaunch(tx *sql.Tx, runID int64, cause, motive string) error {
	_, err := tx.Exec(`INSERT INTO run_launches (run_id, cause, motive) VALUES (?, ?, ?)`, runID, cause, motive)
	return err
}

// FinishRun clôt une exécution avec son état final et ce qu'elle rapporte.
func (s *Store) FinishRun(id int64, status string, o RunOutcome) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE runs SET status = ?, session_id = ?, error = ?, duration_ms = ?, input_tokens = ?,
		output_tokens = ?, cache_read_tokens = ?, cache_creation_tokens = ?, cost_usd = ?, ended_at = ?, verdict = ?, oom_kills = ? WHERE id = ?`,
		status, o.SessionID, o.Error, o.DurationMS, o.InputTokens, o.OutputTokens, o.CacheReadTokens,
		o.CacheCreationTokens, o.CostUSD, now(), o.Verdict, o.OOMKills, id); err != nil {
		return err
	}
	if o.SessionCostUSD > 0 {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO session_costs (run_id, usd) VALUES (?, ?)`, id, o.SessionCostUSD); err != nil {
			return err
		}
	}
	if o.CostKind != "" {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO partial_costs (run_id, kind) VALUES (?, ?)`, id, o.CostKind); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SessionCost renvoie le dernier cumul non nul d'une session sur un ticket, ou 0. Une exécution sans cumul gardé
// (antérieure à session_costs) a noté ce cumul comme coût.
func (s *Store) SessionCost(ticketID int64, session string) (float64, error) {
	var usd float64
	err := s.db.QueryRow(`SELECT COALESCE(c.usd, r.cost_usd) FROM runs r LEFT JOIN session_costs c ON c.run_id = r.id
		WHERE r.ticket_id = ? AND r.session_id = ? AND COALESCE(c.usd, r.cost_usd) > 0
		ORDER BY r.id DESC LIMIT 1`, ticketID, session).Scan(&usd)
	if errors.Is(mapErr(err), ErrNotFound) {
		return 0, nil
	}
	return usd, err
}

// Run renvoie une exécution.
func (s *Store) Run(id int64) (Run, error) {
	return scanRun(s.db.QueryRow(`SELECT `+runCols+` FROM runs WHERE id = ?`, id))
}

// RunsByTicket liste les exécutions d'un ticket, de la plus ancienne à la plus récente.
func (s *Store) RunsByTicket(ticketID int64) ([]Run, error) {
	rows, err := s.db.Query(`SELECT `+runCols+` FROM runs WHERE ticket_id = ? ORDER BY id`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RunsByProject liste les exécutions d'un projet qui n'ont pas de ticket (Éclaireur), de la plus ancienne
// à la plus récente.
func (s *Store) RunsByProject(projectID int64) ([]Run, error) {
	rows, err := s.db.Query(`SELECT `+runCols+` FROM runs WHERE ticket_id IS NULL AND project_id = ? ORDER BY id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// InterruptRunning marque interrompues les exécutions restées "running" après un arrêt de Newton,
// et remet leurs tickets en attente : ils repartiront seuls. Renvoie le nombre d'exécutions concernées.
func (s *Store) InterruptRunning() (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE tickets SET state = 'idle' WHERE state = 'running'`); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE projects SET launch_state = '' WHERE launch_state = 'running'`); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE audits SET state = 'idle' WHERE state = 'running'`); err != nil {
		return 0, err
	}
	// A ticket whose agent was cut restarts with the resume motive; a ticket in integration has no run to resume.
	if _, err := tx.Exec(`INSERT INTO ticket_launches (ticket_id, cause, motive)
		SELECT ticket_id, '', ? FROM runs WHERE status = 'running' AND ticket_id IS NOT NULL
		ON CONFLICT (ticket_id) DO UPDATE SET motive = excluded.motive`, MotiveResume); err != nil {
		return 0, err
	}
	// What those runs consumed is lost with the stream: their cost is unknown, not zero.
	if _, err := tx.Exec(`INSERT OR REPLACE INTO partial_costs (run_id, kind) SELECT id, ? FROM runs WHERE status = 'running'`, CostUnknown); err != nil {
		return 0, err
	}
	res, err := tx.Exec(`UPDATE runs SET status = 'interrupted', ended_at = ? WHERE status = 'running'`, now())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), tx.Commit()
}

// LastRun renvoie la dernière exécution lancée sur un ticket, s'il y en a une.
func (s *Store) LastRun(ticketID int64) (Run, bool, error) {
	r, err := scanRun(s.db.QueryRow(`SELECT `+runCols+` FROM runs WHERE ticket_id = ? ORDER BY id DESC LIMIT 1`, ticketID))
	if errors.Is(err, ErrNotFound) {
		return Run{}, false, nil
	}
	return r, err == nil, err
}

// LastVerdict renvoie le verdict de la dernière exécution réussie d'un agent sur un ticket, ou "".
func (s *Store) LastVerdict(ticketID int64, agent string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT verdict FROM runs WHERE ticket_id = ? AND agent = ? AND status = 'done'
		ORDER BY id DESC LIMIT 1`, ticketID, agent).Scan(&v)
	if errors.Is(mapErr(err), ErrNotFound) {
		return "", nil
	}
	return v, err
}
