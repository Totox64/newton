package store

import (
	"fmt"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

// seedMesures prépare deux projets, deux abonnements et un ticket par projet.
func seedMesures(t *testing.T) *Store {
	t.Helper()
	s := openUsage(t)
	for _, q := range []string{
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('alpha','u','main','x'), ('beta','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('perso','tok-perso','x'), ('pro','tok-pro','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','T1','d','x'), (2,'feature','T2','d','x')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func (s *Store) mustExec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func (s *Store) addRun(t *testing.T, ticket, project, sub int64, agent, model, status string, at time.Time, dur int64) int64 {
	t.Helper()
	var tk any
	if ticket != 0 {
		tk = ticket
	}
	res, err := s.db.Exec(`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, duration_ms, input_tokens, output_tokens,
		cache_read_tokens, cache_creation_tokens, cost_usd, started_at) VALUES (?,?,?,?,?,?,?,100,10,20,30,0.5,?)`,
		tk, project, sub, agent, model, status, dur, utc(at))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func rowByKey(rows []AxisRow, key string) *AxisRow {
	for i := range rows {
		if rows[i].Key == key {
			return &rows[i]
		}
	}
	return nil
}

func TestRunSummaryAxes(t *testing.T) {
	s := seedMesures(t)
	at := t0.Add(10 * time.Hour)
	s.addRun(t, 1, 1, 1, "developpeur", "opus", "done", at, 1000)
	s.addRun(t, 1, 1, 2, "relecteur", "sonnet", "failed", at, 500)
	s.addRun(t, 2, 2, 1, "developpeur", "opus", "done", at, 2000)
	s.addRun(t, 0, 1, 1, "eclaireur", "sonnet", "done", at, 300) // Éclaireur : projet, pas de ticket
	from, to := t0, t0.Add(24*time.Hour)
	cases := map[string]map[string]struct {
		label string
		runs  int64
	}{
		AxisProject:      {"1": {"alpha", 3}, "2": {"beta", 1}},
		AxisAgent:        {"developpeur": {"developpeur", 2}, "relecteur": {"relecteur", 1}, "eclaireur": {"eclaireur", 1}},
		AxisModel:        {"opus": {"opus", 2}, "sonnet": {"sonnet", 2}},
		AxisSubscription: {"1": {"perso", 3}, "2": {"pro", 1}},
	}
	for axis, want := range cases {
		rows, err := s.RunSummary(axis, from, to)
		if err != nil || len(rows) != len(want) {
			t.Fatalf("%s : %+v %v", axis, rows, err)
		}
		for k, w := range want {
			r := rowByKey(rows, k)
			if r == nil || r.Label != w.label || r.Runs != w.runs {
				t.Fatalf("%s/%s : %+v", axis, k, r)
			}
		}
	}
	rows, _ := s.RunSummary(AxisProject, from, to)
	a := rowByKey(rows, "1")
	if a.DurationMS != 1800 || a.InputTokens != 3*150 || a.OutputTokens != 30 || a.CostUSD != 1.5 || a.Status["done"] != 2 || a.Status["failed"] != 1 {
		t.Fatalf("%+v", a)
	}
	tot := SumRows(rows)
	if tot.Runs != 4 || tot.DurationMS != 3800 || tot.Status["done"] != 3 {
		t.Fatalf("%+v", tot)
	}
	if _, err := s.RunSummary("zzz", from, to); err == nil {
		t.Fatal("axe inconnu accepté")
	}
}

func TestRunSummaryPeriodAndRunning(t *testing.T) {
	s := seedMesures(t)
	s.addRun(t, 1, 1, 1, "developpeur", "opus", "done", t0.Add(-time.Second), 100) // la veille : exclue
	s.addRun(t, 1, 1, 1, "developpeur", "opus", "done", t0, 100)                   // from compris
	s.addRun(t, 1, 1, 1, "developpeur", "opus", "running", t0.Add(time.Hour), 0)   // en cours
	s.addRun(t, 1, 1, 1, "developpeur", "opus", "done", t0.Add(24*time.Hour), 100) // to exclu
	rows, _ := s.RunSummary(AxisAgent, t0, t0.Add(24*time.Hour))
	if len(rows) != 1 || rows[0].Runs != 2 || rows[0].Status["running"] != 1 || rows[0].DurationMS != 100 {
		t.Fatalf("%+v", rows)
	}
}

func (s *Store) addCmd(t *testing.T, run int64, cpu, peak, wait, weight any) {
	t.Helper()
	s.mustExec(t, `INSERT INTO command_measures (run_id, ticket_id, project_id, command, started_at, duration_ms, peak_bytes, cpu_ms, wait_ms, weight)
		SELECT id, ticket_id, project_id, 'cmd', ?, 1, ?, ?, ?, ? FROM runs WHERE id = ?`, utc(t0), peak, cpu, wait, weight, run)
}

func TestRunSummaryKnownValues(t *testing.T) {
	s := seedMesures(t)
	at := t0.Add(time.Hour)
	r1 := s.addRun(t, 1, 1, 1, "developpeur", "opus", "done", at, 1)
	r2 := s.addRun(t, 1, 1, 1, "relecteur", "sonnet", "done", at, 1)
	r3 := s.addRun(t, 1, 1, 1, "testeur", "sonnet", "done", at, 1)
	s.addCmd(t, r1, 100, 500, 7, 2)
	s.addCmd(t, r1, nil, 900, nil, 4)
	s.addCmd(t, r2, nil, nil, nil, nil) // rien de connu
	_ = r3                              // aucune commande
	rows, err := s.RunSummary(AxisAgent, t0, t0.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	d := rowByKey(rows, "developpeur")
	if d.CPU != (Agg{100, 1, 2}) || d.Peak != (Agg{900, 2, 2}) || d.Wait != (Agg{7, 1, 2}) || d.Weight != (Agg{6, 2, 2}) {
		t.Fatalf("%+v", d)
	}
	rel := rowByKey(rows, "relecteur")
	if rel.CPU.Known != 0 || rel.CPU.N != 1 || rel.CPU.Value != 0 || rel.Peak.Known != 0 || rel.Weight.Known != 0 || rel.Wait.Known != 0 {
		t.Fatalf("%+v", rel)
	}
	if tes := rowByKey(rows, "testeur"); tes.CPU.N != 0 || tes.CPU.Known != 0 {
		t.Fatalf("%+v", tes)
	}
	proj, _ := s.RunSummary(AxisProject, t0, t0.Add(24*time.Hour))
	if p := rowByKey(proj, "1"); p.CPU != (Agg{100, 1, 3}) || p.Peak.Value != 900 {
		t.Fatalf("%+v", p)
	}
}

func TestRunSummaryReturnsAndQuestions(t *testing.T) {
	s := seedMesures(t)
	at := t0.Add(time.Hour)
	dev := s.addRun(t, 1, 1, 1, "developpeur", "opus", "done", at, 1)
	rel := s.addRun(t, 1, 1, 2, "relecteur", "sonnet", "done", at, 1)
	s.mustExec(t, `INSERT INTO questions (ticket_id, run_id, text, asked_at) VALUES (1,?,'Q1','x'), (1,?,'Q2','x'), (1,?,'Q3','x')`, dev, dev, rel)
	ins := func(origin string, run any) {
		s.mustExec(t, `INSERT INTO ticket_returns (ticket_id, origin, run_id, at) VALUES (1,?,?,?)`, origin, run, utc(at))
	}
	ins("ci", nil)
	ins("relecteur", rel)
	s.mustExec(t, `INSERT INTO ticket_returns (ticket_id, origin, run_id, at) VALUES (1,'relecteur',?,?)`, rel, utc(t0.Add(-time.Hour))) // hors période
	proj, _ := s.RunSummary(AxisProject, t0, t0.Add(24*time.Hour))
	if p := rowByKey(proj, "1"); p.Returns != 2 || p.Questions != 3 {
		t.Fatalf("%+v", p)
	}
	ag, _ := s.RunSummary(AxisAgent, t0, t0.Add(24*time.Hour))
	if r := rowByKey(ag, "relecteur"); r.Returns != 1 || r.Questions != 1 {
		t.Fatalf("%+v", r)
	}
	if d := rowByKey(ag, "developpeur"); d.Returns != 0 || d.Questions != 2 {
		t.Fatalf("%+v", d)
	}
	sub, _ := s.RunSummary(AxisSubscription, t0, t0.Add(24*time.Hour))
	if r := rowByKey(sub, "2"); r.Returns != 1 {
		t.Fatalf("%+v", r)
	}
	_ = fmt.Sprint()
}
