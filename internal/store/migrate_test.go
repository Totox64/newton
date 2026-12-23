package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// Part d'une base au schéma du plan 1/4 (version 0, tables déjà créées).
func TestMigrateFromV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, step, state, branch, created_at)
		VALUES (1,'feature','ancien','d','specification','done','newton/1-ancien','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','neuf','d','x')`)
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) || v < 2 {
		t.Fatal("version", v)
	}
	tk, _ := s.Ticket(1)
	// Les tickets de l'ancien modèle repartent du Backlog.
	if tk.Step != "backlog" || tk.State != "idle" || tk.Agent != "" || tk.Autonomous != nil || tk.Position != 1 {
		t.Fatalf("%+v", tk)
	}
	if tk2, _ := s.Ticket(2); tk2.Position != 2 || tk2.Step != "backlog" {
		t.Fatalf("%+v", tk2)
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal("seconde ouverture :", err)
	}
	s2.Close()
}

func TestFreshDatabaseIsAtLatestVersion(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatal("version", v)
	}
}

// Une base en version 2 passe en version 3 sans perdre ses tickets.
func TestMigration003(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:2] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 2`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, step, state, created_at)
		VALUES (1,'feature','t','d','recette','validation','x')`)
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v < 3 {
		t.Fatal("version", v)
	}
	tk, err := s.Ticket(1)
	if err != nil || tk.Title != "t" || tk.Step != "recette" || tk.State != "validation" || tk.PRNumber != 0 {
		t.Fatalf("%+v %v", tk, err)
	}
	if p, _ := s.Project(1); p.MergeMethod != "squash" || p.NoCI {
		t.Fatalf("%+v", p)
	}
}

// Une base en version 3 passe en version 4 : le compteur d'essais de nettoyage se lit et s'écrit.
func TestMigration004(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:3] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 3`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'feature','t','d','x')`)
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatal("version", v)
	}
	if tk, _ := s.Ticket(1); tk.CleanupTries != 0 {
		t.Fatalf("%+v", tk)
	}
	s.UpdateTicket(1, func(x *Ticket) { x.CleanupTries = 3 })
	if tk, _ := s.Ticket(1); tk.CleanupTries != 3 {
		t.Fatalf("%+v", tk)
	}
}

// La table des exécutions est reconstruite (ticket facultatif) sans rien perdre ni casser les questions.
func TestMigration005KeepsRuns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:4] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 4`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('q','u','main','x')`)
	db.Exec(`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','tok','x')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (2,'bug','t','d','x')`)
	if _, err := db.Exec(`INSERT INTO runs (ticket_id, subscription_id, agent, model, status, cost_usd, verdict, started_at)
		VALUES (1, 1, 'testeur', 'sonnet', 'done', 0.5, 'ok', '2026-12-20T10:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	db.Exec(`INSERT INTO questions (ticket_id, run_id, text, asked_at) VALUES (1, 1, 'Q ?', 'x')`)
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Run(1)
	if err != nil || r.TicketID != 1 || r.ProjectID != 2 || r.CostUSD != 0.5 || r.Verdict != "ok" || r.Agent != "testeur" {
		t.Fatalf("%+v %v", r, err)
	}
	if q, found, err := s.QuestionByRun(1); err != nil || !found || q.Text != "Q ?" {
		t.Fatal(q, found, err)
	}
	rows, _ := s.db.Query(`PRAGMA foreign_key_check`)
	if rows.Next() {
		t.Fatal("clé étrangère cassée après la migration")
	}
	rows.Close()
	var fk int
	s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	if fk != 1 {
		t.Fatal("clés étrangères non réactivées")
	}
	if p, _ := s.Project(1); p.LaunchState != "" || p.LaunchSheet != "" {
		t.Fatalf("%+v", p)
	}
}

// Une base en version 5 reçoit une date d'expiration un an après la création, sans rien changer d'autre.
func TestMigration006(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:5] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 5`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO subscriptions (name, token, quota_status, five_hour_util, exhausted_until, created_at)
		VALUES ('a','tok','allowed',0.4,1797810000,'2026-03-10T08:00:00Z')`)
	db.Exec(`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`)
	if _, err := db.Exec(`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at)
		VALUES (1, 1, 1, 'testeur', 'sonnet', 'done', '2026-03-11T10:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sub, err := s.Subscription(1)
	if err != nil || sub.ExpiresOn != "2027-03-10" || sub.Name != "a" || sub.Token != "tok" ||
		sub.QuotaStatus != "allowed" || sub.FiveHourUtil != 0.4 || sub.ExhaustedUntil != 1797810000 {
		t.Fatalf("%+v %v", sub, err)
	}
	if r, err := s.Run(1); err != nil || r.SubscriptionID != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	rows, _ := s.db.Query(`PRAGMA foreign_key_check`)
	if rows.Next() {
		t.Fatal("clé étrangère cassée après la migration")
	}
	rows.Close()
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatal("version", v)
	}
}

// Une base en version 7 passe en version 8 : la part de machine se lit et les exécutions ont un compteur d'arrêts forcés.
func TestMigration008(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:7] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 7`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Exec(`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','tok','x')`)
	db.Exec(`INSERT INTO runs (project_id, subscription_id, agent, model, status, started_at) VALUES (1,1,'dev','m','done','x')`)
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if r, err := s.Run(1); err != nil || r.OOMKills != 0 || r.Agent != "dev" {
		t.Fatalf("%+v %v", r, err)
	}
	if cpu, mem, err := s.MachineShare(); err != nil || cpu != 50 || mem != 50 {
		t.Fatal(cpu, mem, err)
	}
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v < 8 || v != len(migrations) {
		t.Fatal("version", v)
	}
}

// Une base en version 8 gagne la table des mesures sans perdre ses données.
func TestMigrateV8AddsCommandMeasures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:8] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 8`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM command_measures`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v < 9 || v != len(migrations) {
		t.Fatal(v)
	}
	if ps, _ := s.Projects(); len(ps) != 1 {
		t.Fatal(ps)
	}
}

// Une base en version 9 gagne pr_title, vide, sans perdre ses tickets.
func TestMigrateV9AddsPRTitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:9] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 9`)
	db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`)
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tk, err := s.CreateTicket(1, "bug", "T", "d")
	if err != nil || tk.PRTitle != "" {
		t.Fatalf("%+v %v", tk, err)
	}
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	if v != len(migrations) {
		t.Fatal(v)
	}
}

// dumpSchema rend (type, nom, sql) de tout le schéma, pour comparer une base neuve et une base migrée.
func dumpSchema(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT type || '|' || name || '|' || COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var l string
		rows.Scan(&l)
		out = append(out, l)
	}
	return out
}

// Une base en version 10 migre vers 11 sans rien perdre, et son schéma est celui d'une base neuve.
func TestMigration011KeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:10] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 10`)
	for _, q := range []string{
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','tok','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, cost_usd, started_at) VALUES (1,1,1,'testeur','sonnet','done',0.5,'2026-12-20T10:00:00Z')`,
		`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at) VALUES (1,1,1,'analyste','sonnet','done','2026-12-20T11:00:00Z')`,
		`INSERT INTO questions (ticket_id, run_id, text, asked_at) VALUES (1,1,'Q1 ?','x')`,
		`INSERT INTO questions (ticket_id, run_id, text, asked_at) VALUES (1,1,'Q2 ?','x')`,
		`INSERT INTO command_measures (run_id, ticket_id, project_id, command, started_at, duration_ms, peak_bytes, cpu_ms, oom_kills)
			VALUES (1,1,1,'ls','2026-12-20T10:00:01Z',12,100,5,0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	snap := func(db *sql.DB) string {
		var out string
		for _, tbl := range []string{"runs", "command_measures", "questions", "tickets", "projects", "subscriptions"} {
			rows, err := db.Query(`SELECT * FROM ` + tbl + ` ORDER BY id`)
			if err != nil {
				t.Fatal(err)
			}
			cols, _ := rows.Columns()
			for rows.Next() {
				vals := make([]any, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				rows.Scan(ptrs...)
				// Les colonnes ajoutées par la migration (en fin de table) ne comptent pas dans la comparaison.
				out += tbl + fmt.Sprint(vals[:len(cols)-map[bool]int{true: 2, false: 0}[tbl == "command_measures" && len(cols) > 10]]) + "\n"
			}
			rows.Close()
		}
		return out
	}
	before := snap(db)
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if after := snap(s.db); after != before {
		t.Fatalf("données changées :\n%s\n---\n%s", before, after)
	}
	ms, _ := s.MeasuresByRun(1)
	if len(ms) != 1 || ms[0].WaitMS != nil || ms[0].Weight != nil {
		t.Fatalf("%+v", ms)
	}
	if n, _ := s.RunQuestions(1); n != 2 {
		t.Fatal("questions", n)
	}
	if n, _ := s.RunQuestions(2); n != 0 {
		t.Fatal("questions", n)
	}

	fresh, err := Open(filepath.Join(t.TempDir(), "neuve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db)
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schémas différents :\n%v\n%v", a, b)
	}
}

// Une base en version 21 garde ses actions d'usage, accepte la nouvelle et refuse toujours une inconnue.
func TestMigration022KeepsUsageActions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:21] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 21`)
	insert := `INSERT INTO usage_actions (at, screen, action, result) VALUES ('2026-12-20T10:00:00Z', 'reglages', ?, 'acceptee')`
	if _, err := db.Exec(insert, "regler_part_machine"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var kept int
	s.db.QueryRow(`SELECT COUNT(*) FROM usage_actions WHERE action = 'regler_part_machine'`).Scan(&kept)
	if kept != 1 {
		t.Fatal("lignes gardées :", kept)
	}
	if _, err := s.db.Exec(insert, "regler_limite_agents"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(insert, "inconnue"); err == nil {
		t.Fatal("action inconnue acceptée")
	}
	fresh, err := Open(filepath.Join(t.TempDir(), "neuve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schémas différents :\n%v\n%v", a, b)
	}
}

// A version 23 database keeps its usage actions, accepts the new one and still refuses an unknown one.
func TestMigration024KeepsUsageActions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:23] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 23`)
	insert := `INSERT INTO usage_actions (at, screen, action, result) VALUES ('2026-12-20T10:00:00Z', 'kanban', ?, 'acceptee')`
	if _, err := db.Exec(insert, "regler_limite_agents"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var kept int
	s.db.QueryRow(`SELECT COUNT(*) FROM usage_actions WHERE action = 'regler_limite_agents'`).Scan(&kept)
	if kept != 1 {
		t.Fatal("kept rows:", kept)
	}
	if _, err := s.db.Exec(insert, ActReordonner); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(insert, "inconnue"); err == nil {
		t.Fatal("unknown action accepted")
	}
	fresh, err := Open(filepath.Join(t.TempDir(), "neuve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schemas differ:\n%v\n%v", a, b)
	}
}

// A section written before passes existed becomes the single, current pass.
func TestMigration025KeepsSections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:24] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 24`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'feature','t','d','x')`,
		`INSERT INTO sections (ticket_id, part, content, updated_at) VALUES (1,'spec','ancienne','2026-12-20T10:00:00Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	all, err := s.Passes(1)
	if err != nil {
		t.Fatal(err)
	}
	if got := all["spec"]; len(got) != 1 || got[0].Number != 1 || got[0].Content != "ancienne" || !got[0].Current {
		t.Fatalf("%+v", all)
	}
	fresh, err := Open(filepath.Join(t.TempDir(), "neuve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schémas différents :\n%v\n%v", a, b)
	}
}

// A version 27 database keeps its usage rows, accepts the resume action and still refuses an unknown one.
func TestMigration028KeepsUsageActions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:27] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec(`PRAGMA user_version = 27`)
	insert := `INSERT INTO usage_actions (at, screen, action, result) VALUES ('2026-12-20T10:00:00Z', 'reglages', ?, 'acceptee')`
	for _, action := range []string{"regler_limite_agents", "reordonner"} {
		if _, err := db.Exec(insert, action); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var kept int
	s.db.QueryRow(`SELECT COUNT(*) FROM usage_actions WHERE action IN ('regler_limite_agents', 'reordonner')`).Scan(&kept)
	if kept != 2 {
		t.Fatal("kept rows:", kept)
	}
	for _, action := range []string{ActReprendreLancements, ActReordonner} {
		if _, err := s.db.Exec(insert, action); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(insert, "inconnue"); err == nil {
		t.Fatal("unknown action accepted")
	}
	fresh, err := Open(filepath.Join(t.TempDir(), "neuve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schemas differ:\n%v\n%v", a, b)
	}
}
