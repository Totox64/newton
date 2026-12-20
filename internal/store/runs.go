package store

import "errors"

// InterruptedMessage est l'erreur portée par un ticket dont l'exécution a été coupée par un redémarrage.
const InterruptedMessage = "interrompu par un redémarrage de Newton"

// Run est une exécution d'agent sur un ticket.
type Run struct {
	ID, TicketID, SubscriptionID                                                int64
	Agent, Model, SessionID, Status, Error                                      string
	DurationMS, InputTokens, OutputTokens, CacheReadTokens, CacheCreationTokens int64
	CostUSD                                                                     float64
}

// RunOutcome est ce qu'une exécution terminée rapporte.
type RunOutcome struct {
	SessionID, Error                                                            string
	DurationMS, InputTokens, OutputTokens, CacheReadTokens, CacheCreationTokens int64
	CostUSD                                                                     float64
}

const runCols = `id, ticket_id, subscription_id, agent, model, session_id, status, error,
	duration_ms, input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens, cost_usd`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.TicketID, &r.SubscriptionID, &r.Agent, &r.Model, &r.SessionID, &r.Status, &r.Error,
		&r.DurationMS, &r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.CostUSD)
	return r, mapErr(err)
}

// StartRun enregistre une exécution qui démarre.
func (s *Store) StartRun(ticketID, subscriptionID int64, agent, model string) (Run, error) {
	res, err := s.db.Exec(`INSERT INTO runs (ticket_id, subscription_id, agent, model, status, started_at)
		VALUES (?, ?, ?, ?, 'running', ?)`, ticketID, subscriptionID, agent, model, now())
	if err != nil {
		return Run{}, mapErr(err)
	}
	id, _ := res.LastInsertId()
	return s.Run(id)
}

// FinishRun clôt une exécution avec son état final et ce qu'elle rapporte.
func (s *Store) FinishRun(id int64, status string, o RunOutcome) error {
	_, err := s.db.Exec(`UPDATE runs SET status = ?, session_id = ?, error = ?, duration_ms = ?, input_tokens = ?,
		output_tokens = ?, cache_read_tokens = ?, cache_creation_tokens = ?, cost_usd = ?, ended_at = ? WHERE id = ?`,
		status, o.SessionID, o.Error, o.DurationMS, o.InputTokens, o.OutputTokens, o.CacheReadTokens,
		o.CacheCreationTokens, o.CostUSD, now(), id)
	return err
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

// InterruptRunning marque interrompues les exécutions restées "running" après un arrêt de Newton,
// et rend leurs tickets relançables. Renvoie le nombre d'exécutions concernées.
func (s *Store) InterruptRunning() (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE tickets SET state = 'failed', error = ? WHERE state = 'running'`, InterruptedMessage); err != nil {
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
