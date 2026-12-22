package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// originBase crée une base en version 18 (avant l'origine des poids) avec une exécution et une mesure.
func originBase(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range append(append([]string(nil), migrations[:18]...),
		`PRAGMA user_version = 18`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','secret','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO runs (ticket_id, project_id, subscription_id, agent, model, status, started_at) VALUES (1,1,1,'analyste','sonnet','done','2026-12-20T10:00:00Z')`,
		`INSERT INTO command_measures (run_id, ticket_id, project_id, command, started_at, duration_ms, weight) VALUES (1,1,1,'go test','2026-12-20T10:00:01Z',12,3)`,
	) {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
}

func TestWeightOriginMigrationAndStorage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	originBase(t, path)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ms, err := s.MeasuresByRun(1)
	if err != nil || len(ms) != 1 || ms[0].Command != "go test" || *ms[0].Weight != 3 || ms[0].Origin != "" {
		t.Fatalf("mesure ancienne : %+v %v", ms, err)
	}

	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	want := []string{"appris", "estimé", "départ", "aucune", ""}
	for i, o := range want {
		if err := s.AddCommandMeasure(CommandMeasure{RunID: 1, Command: "x", StartedAt: at.Add(time.Duration(i) * time.Second), Origin: o}); err != nil {
			t.Fatal(o, err)
		}
	}
	ms, _ = s.MeasuresByProject(1)
	if len(ms) != 6 {
		t.Fatalf("%+v", ms)
	}
	for i, o := range want {
		if ms[i+1].Origin != o {
			t.Errorf("origine %d : %q, attendu %q", i, ms[i+1].Origin, o)
		}
	}
	// Une origine hors liste est refusée, et la mesure avec elle.
	if err := s.AddCommandMeasure(CommandMeasure{RunID: 1, Command: "x", StartedAt: at, Origin: "deviné"}); err == nil {
		t.Error("origine inconnue acceptée")
	}
	// Une exécution inconnue n'écrit rien.
	if err := s.AddCommandMeasure(CommandMeasure{RunID: 999, Command: "x", StartedAt: at, Origin: "appris"}); err != nil {
		t.Error(err)
	}
	var measures, origins int
	s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM command_measures), (SELECT COUNT(*) FROM command_weight_origins)`).Scan(&measures, &origins)
	if measures != 6 || origins != 4 {
		t.Errorf("%d mesures, %d origines", measures, origins)
	}
}
