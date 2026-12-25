package store

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Lectures seules des mesures, pour la commande « newton mesures » des agents. Chaque requête est un SELECT dont
// les colonnes sont listées une à une : elles ne lisent jamais un token, un nom, un texte saisi, une cause
// d'échec, un message du journal ni le texte d'une commande.

// MesuresFilter borne une lecture. From est compris, To exclu. ProjectID 0 : tous les projets. Agent "" : tous.
// Limit borne le nombre de lignes de détail (0 : aucune ligne) ; les comptes portent toujours sur toute la période.
type MesuresFilter struct {
	From, To  time.Time
	ProjectID int64
	Agent     string
	Limit     int
}

// MesuresCount est un nombre d'occurrences pour un nom (état, type d'événement, écran…).
type MesuresCount struct {
	Name string
	N    int64
}

// bound est la forme d'une borne de période pour julianday : toutes les dates de la base sont en UTC.
func bound(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }

// where assemble les conditions d'une lecture. at est la colonne de date, project la colonne du projet,
// agent la colonne de l'agent (vide : le filtre n'a pas de sens ici).
func (f MesuresFilter) where(at, project, agent string) (string, []any) {
	conds := []string{"julianday(" + at + ") >= julianday(?)", "julianday(" + at + ") < julianday(?)"}
	args := []any{bound(f.From), bound(f.To)}
	if f.ProjectID != 0 && project != "" {
		conds = append(conds, project+" = ?")
		args = append(args, f.ProjectID)
	}
	if f.Agent != "" && agent != "" {
		conds = append(conds, agent+" = ?")
		args = append(args, f.Agent)
	}
	return strings.Join(conds, " AND "), args
}

func (s *Store) mesuresCounts(q string, args []any) ([]MesuresCount, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MesuresCount
	for rows.Next() {
		var c MesuresCount
		if err := rows.Scan(&c.Name, &c.N); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) mesuresTotal(q string, args []any) (int, error) {
	var n int
	err := s.db.QueryRow(q, args...).Scan(&n)
	return n, err
}

// EventRow est un événement du journal technique, sans son message. Un identifiant à 0 veut dire « aucun ».
type EventRow struct {
	At                                         time.Time
	Kind                                       string
	ProjectID, TicketID, RunID, SubscriptionID int64
}

// MesuresEvents rend le nombre d'événements par type, puis les événements du plus récent au plus ancien.
// Le filtre d'agent retient les événements rattachés à une exécution de cet agent.
func (s *Store) MesuresEvents(f MesuresFilter) (counts []MesuresCount, rows []EventRow, total int, err error) {
	cond, args := f.where("e.at", "e.project_id", "r.agent")
	from := ` FROM events e LEFT JOIN runs r ON r.id = e.run_id WHERE ` + cond
	if counts, err = s.mesuresCounts(`SELECT e.kind, COUNT(*)`+from+` GROUP BY e.kind ORDER BY COUNT(*) DESC, e.kind`, args); err != nil {
		return
	}
	for _, c := range counts {
		total += int(c.N)
	}
	q, err2 := s.db.Query(`SELECT e.at, e.kind, COALESCE(e.project_id, 0), COALESCE(e.ticket_id, 0), COALESCE(e.run_id, 0), COALESCE(e.subscription_id, 0)`+
		from+` ORDER BY julianday(e.at) DESC, e.id DESC LIMIT ?`, append(args, f.Limit)...)
	if err2 != nil {
		return nil, nil, 0, err2
	}
	defer q.Close()
	for q.Next() {
		var r EventRow
		var at string
		if err = q.Scan(&at, &r.Kind, &r.ProjectID, &r.TicketID, &r.RunID, &r.SubscriptionID); err != nil {
			return
		}
		r.At, _ = time.Parse(time.RFC3339, at)
		rows = append(rows, r)
	}
	err = q.Err()
	return
}

// RunRow est une exécution, sans sa cause d'échec ni son identifiant de session.
type RunRow struct {
	ID, ProjectID, TicketID                                                     int64 // TicketID vaut 0 pour l'Éclaireur
	StartedAt                                                                   time.Time
	Agent, Model, Status, Verdict                                               string
	DurationMS, InputTokens, OutputTokens, CacheReadTokens, CacheCreationTokens int64
	CostUSD                                                                     float64
	CostKind                                                                    string // "", CostUnknown or CostMinimum
	OOMKills, Questions                                                         int
	Cause, Motive                                                               string
}

// MesuresRuns rend le nombre d'exécutions par état, puis les exécutions de la plus récente à la plus ancienne.
func (s *Store) MesuresRuns(f MesuresFilter) (counts []MesuresCount, rows []RunRow, total int, err error) {
	cond, args := f.where("r.started_at", "r.project_id", "r.agent")
	from := ` FROM runs r LEFT JOIN run_questions q ON q.run_id = r.id WHERE ` + cond
	if counts, err = s.mesuresCounts(`SELECT r.status, COUNT(*)`+from+` GROUP BY r.status ORDER BY COUNT(*) DESC, r.status`, args); err != nil {
		return
	}
	for _, c := range counts {
		total += int(c.N)
	}
	q, err2 := s.db.Query(`SELECT r.id, r.project_id, COALESCE(r.ticket_id, 0), r.started_at, r.agent, r.model, r.status, r.verdict, r.duration_ms,
		r.input_tokens, r.output_tokens, r.cache_read_tokens, r.cache_creation_tokens, r.cost_usd, r.oom_kills, COALESCE(q.questions, 0),
		COALESCE((SELECT kind FROM partial_costs WHERE run_id = r.id), ''),
		COALESCE((SELECT cause FROM run_launches WHERE run_id = r.id), ?),
		COALESCE((SELECT motive FROM run_launches WHERE run_id = r.id), ?)`+
		from+` ORDER BY julianday(r.started_at) DESC, r.id DESC LIMIT ?`, append(append([]any{CauseUnknown, MotiveUnknown}, args...), f.Limit)...)
	if err2 != nil {
		return nil, nil, 0, err2
	}
	defer q.Close()
	for q.Next() {
		var r RunRow
		var at string
		if err = q.Scan(&r.ID, &r.ProjectID, &r.TicketID, &at, &r.Agent, &r.Model, &r.Status, &r.Verdict, &r.DurationMS,
			&r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.CacheCreationTokens, &r.CostUSD, &r.OOMKills, &r.Questions, &r.CostKind, &r.Cause, &r.Motive); err != nil {
			return
		}
		r.StartedAt, _ = time.Parse(time.RFC3339, at)
		rows = append(rows, r)
	}
	err = q.Err()
	return
}

// CommandRow est la mesure d'une commande Bash, sans le texte de la commande. Les pointeurs nuls disent « inconnu ».
type CommandRow struct {
	RunID, ProjectID int64
	StartedAt        time.Time
	DurationMS       int64
	PeakBytes, CPUMS *int64
	OOMKills         *int
	WaitMS           *int64
	Weight           *int
	Origin           *string // origine du poids ; nul : inconnue
}

// MesuresCommands rend les mesures de commandes de la plus récente à la plus ancienne, et leur nombre total.
func (s *Store) MesuresCommands(f MesuresFilter) (rows []CommandRow, total int, err error) {
	cond, args := f.where("m.started_at", "m.project_id", "r.agent")
	from := ` FROM command_measures m JOIN runs r ON r.id = m.run_id LEFT JOIN command_weight_origins o ON o.measure_id = m.id WHERE ` + cond
	if total, err = s.mesuresTotal(`SELECT COUNT(*)`+from, args); err != nil {
		return
	}
	q, err2 := s.db.Query(`SELECT m.run_id, m.project_id, m.started_at, m.duration_ms, m.peak_bytes, m.cpu_ms, m.oom_kills, m.wait_ms, m.weight, o.origin`+
		from+` ORDER BY julianday(m.started_at) DESC, m.id DESC LIMIT ?`, append(args, f.Limit)...)
	if err2 != nil {
		return nil, 0, err2
	}
	defer q.Close()
	for q.Next() {
		var r CommandRow
		var at string
		if err = q.Scan(&r.RunID, &r.ProjectID, &at, &r.DurationMS, &r.PeakBytes, &r.CPUMS, &r.OOMKills, &r.WaitMS, &r.Weight, &r.Origin); err != nil {
			return
		}
		r.StartedAt, _ = time.Parse(time.RFC3339Nano, at)
		rows = append(rows, r)
	}
	err = q.Err()
	return
}

func floatPtr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

// UsageStat résume les actions de l'interface d'un écran et d'une action. Action vide : tout l'écran.
// ClicksAvg est la moyenne des clics connus (nil s'ils sont tous inconnus), ClicksUnknown le nombre de lignes écartées.
// ScreenClicksAvg and ScreenClicksUnknown are the same for the screen clicks (see screenClicksCTE).
type UsageStat struct {
	Screen, Action      string
	N, Refused          int64
	ClicksAvg           *float64
	ClicksUnknown       int64
	ScreenClicksAvg     *float64
	ScreenClicksUnknown int64
}

// MesuresUsage rend les totaux par écran, puis les lignes par écran et action, les plus utilisées d'abord.
// Le filtre d'agent n'a pas de sens ici : il est ignoré.
func (s *Store) MesuresUsage(f MesuresFilter) (screens, rows []UsageStat, total int, err error) {
	cond, args := f.where("at", "project_id", "")
	read := func(q string, withAction bool, qargs []any) ([]UsageStat, error) {
		rs, err := s.db.Query(q, qargs...)
		if err != nil {
			return nil, err
		}
		defer rs.Close()
		var out []UsageStat
		for rs.Next() {
			var u UsageStat
			var avg, screenAvg sql.NullFloat64
			var known, screenKnown int64
			dest := []any{&u.Screen}
			if withAction {
				dest = append(dest, &u.Action)
			}
			if err := rs.Scan(append(dest, &u.N, &u.Refused, &avg, &known, &screenAvg, &screenKnown)...); err != nil {
				return nil, err
			}
			u.ClicksAvg, u.ClicksUnknown = floatPtr(avg), u.N-known
			u.ScreenClicksAvg, u.ScreenClicksUnknown = floatPtr(screenAvg), u.N-screenKnown
			out = append(out, u)
		}
		return out, rs.Err()
	}
	const agg = `COUNT(*), COALESCE(SUM(result = 'refusee'), 0), AVG(clicks), COUNT(clicks), AVG(on_screen), COUNT(on_screen)
		FROM usage_actions LEFT JOIN screen_clicks ON usage_id = id WHERE `
	if screens, err = read(screenClicksCTE+`SELECT screen, `+agg+cond+` GROUP BY screen ORDER BY COUNT(*) DESC, screen`, false, args); err != nil {
		return
	}
	if total, err = s.mesuresTotal(`SELECT COUNT(*) FROM (SELECT 1 FROM usage_actions WHERE `+cond+` GROUP BY screen, action)`, args); err != nil {
		return
	}
	rows, err = read(screenClicksCTE+`SELECT screen, action, `+agg+cond+` GROUP BY screen, action ORDER BY COUNT(*) DESC, screen, action LIMIT ?`, true, append(args, f.Limit))
	return
}

// TokenRow regroupe les exécutions d'un agent, d'un modèle et d'un projet.
type TokenRow struct {
	Agent, Model                                                  string
	ProjectID                                                     int64
	Runs, InputTokens, OutputTokens, CacheReadTokens, CacheCreate int64
	CostUSD                                                       float64
	CostsUnknown, CostsMinimum                                    int64 // runs of unknown cost, of minimum cost
}

// MesuresTokenRows rend les exécutions de la période groupées par agent, modèle et projet. Sans limite : le
// regroupement final (agent, étape, modèle ou projet) est fait par l'appelant.
func (s *Store) MesuresTokenRows(f MesuresFilter) ([]TokenRow, error) {
	cond, args := f.where("started_at", "project_id", "agent")
	rs, err := s.db.Query(`SELECT agent, model, project_id, COUNT(*), SUM(input_tokens), SUM(output_tokens), SUM(cache_read_tokens),
		SUM(cache_creation_tokens), SUM(cost_usd),
		SUM(COALESCE(p.kind, '') = 'inconnu'), SUM(COALESCE(p.kind, '') = 'minimum')
		FROM runs LEFT JOIN partial_costs p ON p.run_id = runs.id WHERE `+cond+` GROUP BY agent, model, project_id ORDER BY agent, model, project_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []TokenRow
	for rs.Next() {
		var r TokenRow
		if err := rs.Scan(&r.Agent, &r.Model, &r.ProjectID, &r.Runs, &r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.CacheCreate, &r.CostUSD, &r.CostsUnknown, &r.CostsMinimum); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}

// ReturnRow compte des retours vers le Développeur, ou des relances (Origin « relance »), d'un agent, d'un
// modèle et d'un projet. Agent et Model sont vides quand aucune exécution n'est rattachée.
type ReturnRow struct {
	Origin, Agent, Model string
	ProjectID, N         int64
}

// MesuresReturns rend les retours vers le Développeur (par origine) et les relances de la période. Ils sont
// rattachés à l'exécution qui les a rendus ; à défaut, seul le projet est connu.
func (s *Store) MesuresReturns(f MesuresFilter) ([]ReturnRow, error) {
	var out []ReturnRow
	read := func(q string, args []any) error {
		rs, err := s.db.Query(q, args...)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r ReturnRow
			if err := rs.Scan(&r.Origin, &r.Agent, &r.Model, &r.ProjectID, &r.N); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rs.Err()
	}
	cond, args := f.where("t.at", "tk.project_id", "r.agent")
	if err := read(`SELECT t.origin, COALESCE(r.agent, ''), COALESCE(r.model, ''), tk.project_id, COUNT(*) FROM ticket_returns t
		JOIN tickets tk ON tk.id = t.ticket_id LEFT JOIN runs r ON r.id = t.run_id WHERE `+cond+`
		GROUP BY t.origin, r.agent, r.model, tk.project_id`, args); err != nil {
		return nil, err
	}
	cond, args = f.where("e.at", "e.project_id", "r.agent")
	if err := read(`SELECT 'relance', COALESCE(r.agent, ''), COALESCE(r.model, ''), COALESCE(e.project_id, 0), COUNT(*) FROM events e
		LEFT JOIN runs r ON r.id = e.run_id WHERE e.kind = 'relance' AND `+cond+`
		GROUP BY r.agent, r.model, e.project_id`, args); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Origin != b.Origin {
			return a.Origin < b.Origin
		}
		if a.Agent != b.Agent {
			return a.Agent < b.Agent
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.ProjectID < b.ProjectID
	})
	return out, nil
}

// LaunchRow groups the runs of a cause and a motive. Agent, Model and ProjectID of the embedded TokenRow are empty.
type LaunchRow struct {
	Cause, Motive string
	TokenRow
}

// MesuresLaunchRows returns the runs of the period grouped by cause and motive.
func (s *Store) MesuresLaunchRows(f MesuresFilter) ([]LaunchRow, error) {
	cond, args := f.where("started_at", "project_id", "agent")
	rs, err := s.db.Query(`SELECT COALESCE(l.cause, ?), COALESCE(l.motive, ?), COUNT(*), SUM(input_tokens), SUM(output_tokens),
		SUM(cache_read_tokens), SUM(cache_creation_tokens), SUM(cost_usd),
		SUM(COALESCE(p.kind, '') = 'inconnu'), SUM(COALESCE(p.kind, '') = 'minimum')
		FROM runs LEFT JOIN partial_costs p ON p.run_id = runs.id LEFT JOIN run_launches l ON l.run_id = runs.id
		WHERE `+cond+` GROUP BY 1, 2 ORDER BY 1, 2`, append([]any{CauseUnknown, MotiveUnknown}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []LaunchRow
	for rs.Next() {
		var r LaunchRow
		if err := rs.Scan(&r.Cause, &r.Motive, &r.Runs, &r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.CacheCreate, &r.CostUSD,
			&r.CostsUnknown, &r.CostsMinimum); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}

// LaunchReturnRow counts returns to the Developer, or restarts (Origin « relance »), by the cause and the motive of the
// run they are attached to. Both are empty when no run is attached.
type LaunchReturnRow struct {
	Origin, Cause, Motive string
	N                     int64
}

// MesuresLaunchReturns returns the returns and restarts of the period, as MesuresReturns does, seen from the launch of
// their run.
func (s *Store) MesuresLaunchReturns(f MesuresFilter) ([]LaunchReturnRow, error) {
	var out []LaunchReturnRow
	const launch = `CASE WHEN r.id IS NULL THEN '' ELSE COALESCE(l.cause, ?) END,
		CASE WHEN r.id IS NULL THEN '' ELSE COALESCE(l.motive, ?) END`
	read := func(q string, args []any) error {
		rs, err := s.db.Query(q, append([]any{CauseUnknown, MotiveUnknown}, args...)...)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r LaunchReturnRow
			if err := rs.Scan(&r.Origin, &r.Cause, &r.Motive, &r.N); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rs.Err()
	}
	cond, args := f.where("t.at", "tk.project_id", "r.agent")
	if err := read(`SELECT t.origin, `+launch+`, COUNT(*) FROM ticket_returns t JOIN tickets tk ON tk.id = t.ticket_id
		LEFT JOIN runs r ON r.id = t.run_id LEFT JOIN run_launches l ON l.run_id = r.id WHERE `+cond+`
		GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, args); err != nil {
		return nil, err
	}
	cond, args = f.where("e.at", "e.project_id", "r.agent")
	if err := read(`SELECT 'relance', `+launch+`, COUNT(*) FROM events e LEFT JOIN runs r ON r.id = e.run_id
		LEFT JOIN run_launches l ON l.run_id = r.id WHERE e.kind = 'relance' AND `+cond+`
		GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, args); err != nil {
		return nil, err
	}
	return out, nil
}

// Snapshot rend le contenu ordonné de toutes les tables, pour prouver qu'une lecture ne change rien (tests).
func (s *Store) Snapshot() (map[string][]string, error) {
	tr, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var names []string
	for tr.Next() {
		var n string
		if err := tr.Scan(&n); err != nil {
			tr.Close()
			return nil, err
		}
		names = append(names, n)
	}
	tr.Close()
	out := map[string][]string{}
	for _, n := range names {
		rs, err := s.db.Query(`SELECT * FROM "` + n + `"`)
		if err != nil {
			return nil, err
		}
		cols, _ := rs.Columns()
		lines := []string{}
		for rs.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rs.Scan(ptrs...); err != nil {
				rs.Close()
				return nil, err
			}
			parts := make([]string, len(vals))
			for i, v := range vals {
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				parts[i] = fmt.Sprintf("%v", v)
			}
			lines = append(lines, strings.Join(parts, "\x1f"))
		}
		rs.Close()
		sort.Strings(lines)
		out[n] = lines
	}
	return out, nil
}

// MesuresProjectExists dit si un projet existe, sans lire aucune de ses colonnes de texte.
func (s *Store) MesuresProjectExists(id int64) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM projects WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}
