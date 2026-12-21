package store

import (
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
}

// AddCommandMeasure enregistre une mesure. Le ticket et le projet sont ceux de l'exécution.
func (s *Store) AddCommandMeasure(m CommandMeasure) error {
	_, err := s.db.Exec(`INSERT INTO command_measures (run_id, ticket_id, project_id, command, started_at, duration_ms, peak_bytes, cpu_ms, oom_kills, wait_ms, weight)
		SELECT id, ticket_id, project_id, ?, ?, ?, ?, ?, ?, ?, ? FROM runs WHERE id = ?`,
		m.Command, m.StartedAt.UTC().Format(time.RFC3339Nano), m.DurationMS, m.PeakBytes, m.CPUMS, m.OOMKills, m.WaitMS, m.Weight, m.RunID)
	return mapErr(err)
}

const measureCols = `id, run_id, COALESCE(ticket_id, 0), project_id, command, started_at, duration_ms, peak_bytes, cpu_ms, oom_kills, wait_ms, weight`

func (s *Store) measures(where string, arg int64) ([]CommandMeasure, error) {
	rows, err := s.db.Query(`SELECT `+measureCols+` FROM command_measures WHERE `+where+` = ? ORDER BY started_at, id`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CommandMeasure
	for rows.Next() {
		var m CommandMeasure
		var started string
		if err := rows.Scan(&m.ID, &m.RunID, &m.TicketID, &m.ProjectID, &m.Command, &started, &m.DurationMS, &m.PeakBytes, &m.CPUMS, &m.OOMKills, &m.WaitMS, &m.Weight); err != nil {
			return nil, err
		}
		m.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
		out = append(out, m)
	}
	return out, rows.Err()
}

// MeasuresByTicket rend les mesures des exécutions d'un ticket, dans l'ordre chronologique des commandes.
func (s *Store) MeasuresByTicket(ticketID int64) ([]CommandMeasure, error) {
	return s.measures("ticket_id", ticketID)
}

// MeasuresByRun rend les mesures d'une exécution (Éclaireur compris), dans l'ordre chronologique.
func (s *Store) MeasuresByRun(runID int64) ([]CommandMeasure, error) {
	return s.measures("run_id", runID)
}

// MeasuresByProject rend les mesures de toutes les exécutions d'un projet (Éclaireur compris), dans l'ordre chronologique.
func (s *Store) MeasuresByProject(projectID int64) ([]CommandMeasure, error) {
	return s.measures("project_id", projectID)
}
