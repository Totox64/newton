package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// A version 22 database with a closed audit, a stopped one and their runs migrates without loss.
func TestMigration023AddsSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:22] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 22`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','tok','x')`,
		`INSERT INTO runs (project_id, subscription_id, agent, model, status, started_at) VALUES (1,1,'auditeur','opus','done','x')`,
		`INSERT INTO runs (project_id, subscription_id, agent, model, status, started_at) VALUES (1,1,'auditeur','opus','failed','x')`,
		`INSERT INTO audits (project_id, auto, state, pass, created, discarded, started_at, ended_at) VALUES (1,0,'done','usage',5,2,41,43)`,
		`INSERT INTO audits (project_id, auto, state, pass, tries, error, created, discarded, started_at) VALUES (1,1,'failed','tokens',1,'boum',2,3,42)`,
		`INSERT INTO audit_runs (run_id, audit_id, pass) VALUES (1,1,'usage')`,
		`INSERT INTO audit_runs (run_id, audit_id, pass) VALUES (2,2,'tokens')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()

	s := openStore(t, path)
	closed, err := s.Audit(1)
	if err != nil || closed.WithSelection || closed.State != AuditDone || closed.Pass != PassUsage || closed.Created != 5 || closed.Discarded != 2 || closed.EndedAt.UnixNano() != 43 {
		t.Fatalf("%+v %v", closed, err)
	}
	open, err := s.Audit(2)
	if err != nil || !open.WithSelection || !open.Auto || open.State != AuditFailed || open.Pass != PassTokens || open.Tries != 1 || open.Error != "boum" || open.Created != 2 || open.Discarded != 3 || open.StartedAt.UnixNano() != 42 {
		t.Fatalf("%+v %v", open, err)
	}
	runs, err := s.AuditRuns(1)
	if err != nil || len(runs) != 2 || runs[2] != (AuditRun{Audit: 2, Pass: PassTokens}) {
		t.Fatal(runs, err)
	}
	if _, err := s.db.Exec(`UPDATE audits SET pass = 'selection' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	fresh := openStore(t, filepath.Join(t.TempDir(), "neuve.db"))
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schémas différents :\n%v\n%v", a, b)
	}
}

func TestCandidatesAndCounts(t *testing.T) {
	s := auditStore(t)
	a := newAudit(t, s)
	if !a.WithSelection {
		t.Fatal("un audit neuf a une sélection")
	}
	for _, q := range []string{
		`INSERT INTO audit_candidates (audit_id, pass, kind, title, description) VALUES (1,'usage','bug','un','d1')`,
		`INSERT INTO audit_candidates (audit_id, pass, kind, title, description, capture) VALUES (1,'ergonomie','feature','deux','d2', x'89')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Candidates(1)
	want := []Candidate{
		{ID: 1, Audit: 1, Pass: PassUsage, Kind: "bug", Title: "un", Description: "d1"},
		{ID: 2, Audit: 1, Pass: PassErgonomie, Kind: "feature", Title: "deux", Description: "d2"},
	}
	if err != nil || fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Fatalf("%+v %v", got, err)
	}
	if other, err := s.Candidates(2); err != nil || len(other) != 0 {
		t.Fatal(other, err)
	}
	if found, reserved, err := s.CandidateCounts(a.ID); err != nil || found != 2 || reserved != 0 {
		t.Fatal(found, reserved, err)
	}
	s.db.Exec(`UPDATE audits SET state = 'abandoned'`)
	b := newAudit(t, s)
	if found, reserved, err := s.CandidateCounts(b.ID); err != nil || found != 0 || reserved != 2 {
		t.Fatal(found, reserved, err)
	}
}
