package store

import (
	"slices"
	"time"
)

// CommandMeasure est le relevé d'une commande Bash d'un agent. Les pointeurs nuls disent « inconnu » (machine
// sans plafond posable) : ce n'est pas zéro.
type CommandMeasure struct {
	ID, RunID, TicketID, ProjectID int64 // TicketID vaut 0 pour l'Éclaireur
	Command                        string
	StartedAt                      time.Time
	DurationMS                     int64
	PeakBytes, CPUMS               *int64
	OOMKills                       *int
	// WaitMS est le temps passé dans la file d'attente et Weight le poids compté. Nuls pour les mesures
	// d'avant la migration 011 : « inconnu », pas zéro.
	WaitMS *int64
	Weight *int
	// Origin est l'origine du poids au passage au hook (appris, estimé, départ, aucune). Vide : inconnue.
	Origin string
}

// AddCommandMeasure enregistre une mesure et l'origine de son poids. Le ticket et le projet sont ceux de l'exécution.
func (s *Store) AddCommandMeasure(m CommandMeasure) error {
	tx, err := s.db.Begin()
	if err != nil {
		return mapErr(err)
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO command_measures (run_id, ticket_id, project_id, command, started_at, duration_ms, peak_bytes, cpu_ms, oom_kills, wait_ms, weight)
		SELECT id, ticket_id, project_id, ?, ?, ?, ?, ?, ?, ?, ? FROM runs WHERE id = ?`,
		m.Command, m.StartedAt.UTC().Format(time.RFC3339Nano), m.DurationMS, m.PeakBytes, m.CPUMS, m.OOMKills, m.WaitMS, m.Weight, m.RunID)
	if err != nil {
		return mapErr(err)
	}
	// Exécution inconnue : aucune mesure, donc aucune origine.
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return mapErr(err)
	}
	if m.Origin != "" {
		id, err := res.LastInsertId()
		if err != nil {
			return mapErr(err)
		}
		if _, err := tx.Exec(`INSERT INTO command_weight_origins (measure_id, origin) VALUES (?, ?)`, id, m.Origin); err != nil {
			return mapErr(err)
		}
	}
	return mapErr(tx.Commit())
}

const measureCols = `id, run_id, COALESCE(ticket_id, 0), project_id, command, started_at, duration_ms, peak_bytes, cpu_ms, oom_kills, wait_ms, weight, COALESCE(o.origin, '')`

// measures reads the measures matching a condition, in chronological order.
func (s *Store) measures(cond string, args ...any) ([]CommandMeasure, error) {
	rows, err := s.db.Query(`SELECT `+measureCols+` FROM command_measures LEFT JOIN command_weight_origins o ON o.measure_id = command_measures.id WHERE `+cond+` ORDER BY started_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CommandMeasure
	for rows.Next() {
		var m CommandMeasure
		var started string
		if err := rows.Scan(&m.ID, &m.RunID, &m.TicketID, &m.ProjectID, &m.Command, &started, &m.DurationMS, &m.PeakBytes, &m.CPUMS, &m.OOMKills, &m.WaitMS, &m.Weight, &m.Origin); err != nil {
			return nil, err
		}
		m.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
		out = append(out, m)
	}
	return out, rows.Err()
}

// MeasuresByTicket rend les mesures des exécutions d'un ticket, dans l'ordre chronologique des commandes.
func (s *Store) MeasuresByTicket(ticketID int64) ([]CommandMeasure, error) {
	return s.measures("ticket_id = ?", ticketID)
}

// MeasuresByRun rend les mesures d'une exécution (Éclaireur compris), dans l'ordre chronologique.
func (s *Store) MeasuresByRun(runID int64) ([]CommandMeasure, error) {
	return s.measures("run_id = ?", runID)
}

// MeasuresByProject rend les mesures de toutes les exécutions d'un projet (Éclaireur compris), dans l'ordre chronologique.
func (s *Store) MeasuresByProject(projectID int64) ([]CommandMeasure, error) {
	return s.measures("project_id = ?", projectID)
}

// WeighedMeasures returns the measures with a counted weight of 1 to 5, or a learned or estimated weight of 0, whose command
// started in [from, to), in chronological order. Only the fields needed to judge a weight are read: the history can be long.
func (s *Store) WeighedMeasures(from, to time.Time) ([]CommandMeasure, error) {
	cond, args := MesuresFilter{From: from, To: to}.where("started_at", "", "")
	rows, err := s.db.Query(`SELECT COALESCE(ticket_id, 0), project_id, command, started_at, duration_ms, peak_bytes, cpu_ms, weight, COALESCE(o.origin, '')
		FROM command_measures LEFT JOIN command_weight_origins o ON o.measure_id = command_measures.id
		WHERE (weight BETWEEN 1 AND 5 OR (weight = 0 AND o.origin IN ('appris', 'estimé'))) AND `+cond, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CommandMeasure
	for rows.Next() {
		var m CommandMeasure
		var started string
		if err := rows.Scan(&m.TicketID, &m.ProjectID, &m.Command, &started, &m.DurationMS, &m.PeakBytes, &m.CPUMS, &m.Weight, &m.Origin); err != nil {
			return nil, err
		}
		m.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
		out = append(out, m)
	}
	// started_at has optional fractions of a second, so its text order is not quite chronological.
	slices.SortStableFunc(out, func(a, b CommandMeasure) int { return a.StartedAt.Compare(b.StartedAt) })
	return out, rows.Err()
}

// HasMeasures reports whether at least one command has ever been measured.
func (s *Store) HasMeasures() bool { return s.has("command_measures") }
