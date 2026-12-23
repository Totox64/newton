package store

import (
	"fmt"
	"time"
)

// Axes de la synthèse des exécutions.
const (
	AxisProject      = "projet"
	AxisAgent        = "agent"
	AxisModel        = "modele"
	AxisSubscription = "abonnement"
)

// axisCols associe un axe à sa colonne de `runs` : aucun texte venu de l'extérieur n'entre dans le SQL.
var axisCols = map[string]string{
	AxisProject: "project_id", AxisAgent: "agent", AxisModel: "model", AxisSubscription: "subscription_id",
}

// axisLabels donne le libellé brut d'une valeur d'axe (le nom d'un projet ou d'un abonnement, sinon la valeur).
var axisLabels = map[string]string{
	AxisProject:      `COALESCE((SELECT name FROM projects WHERE id = rr.k), '')`,
	AxisSubscription: `COALESCE((SELECT name FROM subscriptions WHERE id = rr.k), '')`,
	AxisAgent:        `rr.k`, AxisModel: `rr.k`,
}

// ValidAxis dit si l'axe est connu.
func ValidAxis(axis string) bool { _, ok := axisCols[axis]; return ok }

// Agg est une mesure de commandes agrégée. Known est le nombre de commandes dont la valeur est connue, N le nombre de
// commandes : Known = 0 veut dire « inconnu » (et non zéro), 0 < Known < N une valeur calculée sur une partie.
type Agg struct{ Value, Known, N int64 }

// AxisRow est une ligne de la synthèse : une valeur de l'axe, sur la période.
type AxisRow struct {
	Key, Label                string // Key : id (projet, abonnement) ou nom brut (agent, modèle)
	Runs, DurationMS          int64
	InputTokens, OutputTokens int64 // l'entrée compte le cache
	CostUSD                   float64
	CostsUnknown              int64 // runs whose cost is unknown
	CostsMinimum              int64 // runs whose cost is only a minimum
	Status                    map[string]int64
	Questions, Returns        int64
	CPU, Peak, Weight, Wait   Agg // CPU et attente : sommes (ms) ; pic : maximum (octets) ; poids : somme (diviser par Known)
}

func utc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// RunSummary rend une ligne par valeur de l'axe ayant au moins une exécution commencée entre from (compris) et to
// (exclu), triées par nombre d'exécutions décroissant. Tout est calculé par la base : aucune exécution n'est lue une
// à une. Les colonnes d'erreur, de session, de commande et de texte ne sont jamais lues.
func (s *Store) RunSummary(axis string, from, to time.Time) ([]AxisRow, error) {
	col, ok := axisCols[axis]
	if !ok {
		return nil, fmt.Errorf("axe inconnu : %q", axis)
	}
	f, t := utc(from), utc(to)
	const per = `, cm AS (SELECT run_id, SUM(cpu_ms) cpu, COUNT(cpu_ms) cpu_k, MAX(peak_bytes) peak, COUNT(peak_bytes) peak_k,
		SUM(weight) w, COUNT(weight) w_k, SUM(wait_ms) wait, COUNT(wait_ms) wait_k, COUNT(*) n
		FROM command_measures WHERE run_id IN (SELECT id FROM rr) GROUP BY run_id)`
	with := `WITH rr AS (SELECT id, ` + col + ` AS k, status, duration_ms, input_tokens + cache_read_tokens + cache_creation_tokens AS tin,
		output_tokens, cost_usd, COALESCE((SELECT kind FROM partial_costs WHERE run_id = runs.id), '') AS cost_kind FROM runs WHERE started_at >= ? AND started_at < ?)` + per
	rows, err := s.db.Query(with+`
		SELECT CAST(rr.k AS TEXT), `+axisLabels[axis]+`, COUNT(*), SUM(rr.duration_ms), SUM(rr.tin), SUM(rr.output_tokens), SUM(rr.cost_usd),
			SUM(rr.cost_kind = 'inconnu'), SUM(rr.cost_kind = 'minimum'),
			COALESCE(SUM(cm.cpu), 0), COALESCE(SUM(cm.cpu_k), 0), COALESCE(MAX(cm.peak), 0), COALESCE(SUM(cm.peak_k), 0),
			COALESCE(SUM(cm.w), 0), COALESCE(SUM(cm.w_k), 0), COALESCE(SUM(cm.wait), 0), COALESCE(SUM(cm.wait_k), 0), COALESCE(SUM(cm.n), 0)
		FROM rr LEFT JOIN cm ON cm.run_id = rr.id GROUP BY rr.k ORDER BY COUNT(*) DESC, 2, 1`, f, t)
	if err != nil {
		return nil, err
	}
	var out []AxisRow
	idx := map[string]*AxisRow{}
	for rows.Next() {
		var r AxisRow
		var n int64
		if err := rows.Scan(&r.Key, &r.Label, &r.Runs, &r.DurationMS, &r.InputTokens, &r.OutputTokens, &r.CostUSD,
			&r.CostsUnknown, &r.CostsMinimum,
			&r.CPU.Value, &r.CPU.Known, &r.Peak.Value, &r.Peak.Known, &r.Weight.Value, &r.Weight.Known, &r.Wait.Value, &r.Wait.Known, &n); err != nil {
			rows.Close()
			return nil, err
		}
		r.CPU.N, r.Peak.N, r.Weight.N, r.Wait.N = n, n, n, n
		r.Status = map[string]int64{}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range out {
		idx[out[i].Key] = &out[i]
	}
	if err := s.addCounts(with+`SELECT CAST(k AS TEXT), status, COUNT(*) FROM rr GROUP BY k, status`, []any{f, t}, func(r *AxisRow, st string, n int64) { r.Status[st] = n }, idx); err != nil {
		return nil, err
	}
	if err := s.addCounts(with+`SELECT CAST(rr.k AS TEXT), '', COUNT(q.id) FROM rr JOIN questions q ON q.run_id = rr.id GROUP BY rr.k`, []any{f, t},
		func(r *AxisRow, _ string, n int64) { r.Questions = n }, idx); err != nil {
		return nil, err
	}
	// Retours : sur l'axe projet, tous ceux des tickets du projet ; sinon seulement ceux rattachés à une exécution.
	retQ := `SELECT CAST(r.` + col + ` AS TEXT), '', COUNT(*) FROM ticket_returns tr JOIN runs r ON r.id = tr.run_id WHERE tr.at >= ? AND tr.at < ? GROUP BY r.` + col
	if axis == AxisProject {
		retQ = `SELECT CAST(t.project_id AS TEXT), '', COUNT(*) FROM ticket_returns tr JOIN tickets t ON t.id = tr.ticket_id WHERE tr.at >= ? AND tr.at < ? GROUP BY t.project_id`
	}
	if err := s.addCounts(retQ, []any{f, t}, func(r *AxisRow, _ string, n int64) { r.Returns = n }, idx); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) addCounts(query string, args []any, set func(*AxisRow, string, int64), idx map[string]*AxisRow) error {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k, st string
		var n int64
		if err := rows.Scan(&k, &st, &n); err != nil {
			return err
		}
		if r := idx[k]; r != nil {
			set(r, st, n)
		}
	}
	return rows.Err()
}

// SumRows additionne les lignes d'une synthèse (ligne de total) : sommes, maximum pour le pic de RAM.
func SumRows(rows []AxisRow) AxisRow {
	t := AxisRow{Label: "Total", Status: map[string]int64{}}
	for _, r := range rows {
		t.Runs += r.Runs
		t.DurationMS += r.DurationMS
		t.InputTokens += r.InputTokens
		t.OutputTokens += r.OutputTokens
		t.CostUSD += r.CostUSD
		t.CostsUnknown += r.CostsUnknown
		t.CostsMinimum += r.CostsMinimum
		t.Questions += r.Questions
		t.Returns += r.Returns
		for k, v := range r.Status {
			t.Status[k] += v
		}
		for _, p := range []struct{ dst, src *Agg }{{&t.CPU, &r.CPU}, {&t.Weight, &r.Weight}, {&t.Wait, &r.Wait}} {
			p.dst.Value += p.src.Value
			p.dst.Known += p.src.Known
			p.dst.N += p.src.N
		}
		t.Peak.Value = max(t.Peak.Value, r.Peak.Value)
		t.Peak.Known += r.Peak.Known
		t.Peak.N += r.Peak.N
	}
	return t
}

// RunLine est une exécution de la liste d'une ligne de synthèse. Elle ne porte ni erreur, ni session, ni commande.
// TicketID vaut 0 pour une exécution de projet (Éclaireur).
type RunLine struct {
	ID                        int64
	StartedAt                 time.Time
	ProjectID                 int64
	ProjectName               string
	TicketID                  int64
	TicketTitle               string
	TicketCanceled            bool
	Agent, Subscription       string // l'abonnement par son nom
	Model, Status             string
	DurationMS                int64
	InputTokens, OutputTokens int64 // l'entrée compte le cache
	CostUSD                   float64
	CostKind                  string // "", CostUnknown or CostMinimum
}

// AxisRuns rend une page des exécutions d'une valeur d'axe commencées entre from (compris) et to (exclu), de la plus
// récente à la plus ancienne, et leur nombre total.
func (s *Store) AxisRuns(axis, key string, from, to time.Time, limit, offset int) ([]RunLine, int64, error) {
	col, ok := axisCols[axis]
	if !ok {
		return nil, 0, fmt.Errorf("axe inconnu : %q", axis)
	}
	where := `r.started_at >= ? AND r.started_at < ? AND CAST(r.` + col + ` AS TEXT) = ?`
	args := []any{utc(from), utc(to), key}
	var total int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM runs r WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(`SELECT r.id, r.started_at, r.project_id, p.name, COALESCE(r.ticket_id, 0), COALESCE(t.title, ''), COALESCE(t.archived, 0),
		r.agent, COALESCE(sb.name, ''), r.model, r.status, r.duration_ms, r.input_tokens + r.cache_read_tokens + r.cache_creation_tokens,
		r.output_tokens, r.cost_usd,
		COALESCE((SELECT kind FROM partial_costs WHERE run_id = r.id), '')
		FROM runs r JOIN projects p ON p.id = r.project_id LEFT JOIN tickets t ON t.id = r.ticket_id
		LEFT JOIN subscriptions sb ON sb.id = r.subscription_id
		WHERE `+where+` ORDER BY r.started_at DESC, r.id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []RunLine
	for rows.Next() {
		var l RunLine
		var at string
		if err := rows.Scan(&l.ID, &at, &l.ProjectID, &l.ProjectName, &l.TicketID, &l.TicketTitle, &l.TicketCanceled,
			&l.Agent, &l.Subscription, &l.Model, &l.Status, &l.DurationMS, &l.InputTokens, &l.OutputTokens, &l.CostUSD, &l.CostKind); err != nil {
			return nil, 0, err
		}
		l.StartedAt, _ = time.Parse(time.RFC3339, at)
		out = append(out, l)
	}
	return out, total, rows.Err()
}

// EventLine est un événement du journal technique avec les noms de ce qu'il désigne.
type EventLine struct {
	Event
	ProjectName, SubscriptionName, TicketTitle string
	TicketCanceled                             bool
}

// EventsPage rend une page des événements, du plus récent au plus ancien, et leur nombre total.
func (s *Store) EventsPage(limit, offset int) ([]EventLine, int64, error) {
	var total int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(`SELECT e.id, e.at, e.kind, e.message, COALESCE(e.project_id, 0), COALESCE(e.ticket_id, 0), COALESCE(e.run_id, 0),
		COALESCE(e.subscription_id, 0), COALESCE(p.name, ''), COALESCE(sb.name, ''), COALESCE(t.title, ''), COALESCE(t.archived, 0)
		FROM events e LEFT JOIN projects p ON p.id = e.project_id LEFT JOIN subscriptions sb ON sb.id = e.subscription_id
		LEFT JOIN tickets t ON t.id = e.ticket_id ORDER BY e.at DESC, e.id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []EventLine
	for rows.Next() {
		var l EventLine
		var at string
		if err := rows.Scan(&l.ID, &at, &l.Kind, &l.Message, &l.ProjectID, &l.TicketID, &l.RunID, &l.SubscriptionID,
			&l.ProjectName, &l.SubscriptionName, &l.TicketTitle, &l.TicketCanceled); err != nil {
			return nil, 0, err
		}
		l.At, _ = time.Parse(time.RFC3339, at)
		out = append(out, l)
	}
	return out, total, rows.Err()
}

func (s *Store) has(table string) bool {
	var one int
	return s.db.QueryRow(`SELECT 1 FROM `+table+` LIMIT 1`).Scan(&one) == nil
}

// HasRuns dit si au moins une exécution est enregistrée.
func (s *Store) HasRuns() bool { return s.has("runs") }

// HasEvents dit si le journal technique contient au moins un événement.
func (s *Store) HasEvents() bool { return s.has("events") }
