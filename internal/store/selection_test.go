package store

import (
	"database/sql"
	"errors"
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
	fresh := openFresh(t, filepath.Join(t.TempDir(), "neuve.db"))
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schémas différents :\n%v\n%v", a, b)
	}
}

// A base in version 31 keeps its audits and usage rows, and accepts the selection alone.
func TestMigration032AddsSelectionOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:31] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 31`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO audits (project_id, auto, state, pass, created, discarded, started_at, ended_at) VALUES (1,1,'done','selection',5,2,41,43)`,
		`INSERT INTO usage_actions (at, screen, action, result, project_id) VALUES ('x','kanban','lancer_audit','acceptee',1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()

	s := openStore(t, path)
	a, err := s.Audit(1)
	if err != nil || a.SelectionOnly || a.State != AuditDone || a.Pass != PassSelection || !a.Auto || a.Created != 5 || a.Discarded != 2 || a.EndedAt.UnixNano() != 43 {
		t.Fatalf("%+v %v", a, err)
	}
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM usage_actions WHERE action = 'lancer_audit'`).Scan(&rows); err != nil || rows != 1 {
		t.Fatal(rows, err)
	}
	if err := s.AddUsage(Usage{Screen: ScreenKanban, Action: ActLancerSelection, Result: UsageAcceptee, ProjectID: 1}); err != nil {
		t.Fatal(err)
	}
	fresh := openFresh(t, filepath.Join(t.TempDir(), "neuve.db"))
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

// selecting puts the audit on the selection step, claimed.
func selecting(t *testing.T, s *Store, id int64) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE audits SET pass = 'selection', state = 'idle' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	claim(t, s, id)
}

// candidates fills two audits: an abandoned one (ids 1 and 2) and the open one (ids 3 and 4), on selection.
func candidates(t *testing.T, s *Store) Audit {
	t.Helper()
	add := func(audit int64, pass, title string, capture []byte) {
		if _, err := s.db.Exec(`INSERT INTO audit_candidates (audit_id, pass, kind, title, description, capture) VALUES (?,?,'bug',?,'d',?)`,
			audit, pass, title, capture); err != nil {
			t.Fatal(err)
		}
	}
	old := newAudit(t, s)
	add(old.ID, PassErgonomie, "vieux-ergo", []byte("PNG-ancien"))
	add(old.ID, PassUsage, "vieux-gardé", nil)
	s.db.Exec(`UPDATE audits SET state = 'abandoned'`)
	a := newAudit(t, s)
	add(a.ID, PassTokens, "neuf", nil)
	add(a.ID, PassFiabilite, "périmé", nil)
	selecting(t, s, a.ID)
	return a
}

func TestFinishSelection(t *testing.T) {
	s := auditStore(t)
	a := candidates(t, s)
	placed := map[int64]string{}
	place := func(id int64, png []byte) error { placed[id] = string(png); return nil }
	if err := s.FinishSelection(a.ID, []int64{3, 1}, []int64{4}, place, auditAt); err != nil {
		t.Fatal(err)
	}
	tickets, _ := s.TicketsByProject(1)
	if len(tickets) != 2 || tickets[0].Title != "neuf" || tickets[1].Title != "vieux-ergo" {
		t.Fatalf("%+v", tickets)
	}
	if tickets[0].Origin != (Origin{Audit: "2", Pass: "tokens"}) || tickets[1].Origin != (Origin{Audit: "1", Pass: "ergonomie"}) {
		t.Fatalf("%+v %+v", tickets[0].Origin, tickets[1].Origin)
	}
	if tickets[0].Capture != "" || tickets[1].Capture != CaptureName || len(placed) != 1 || placed[tickets[1].ID] != "PNG-ancien" {
		t.Fatal(tickets[0].Capture, tickets[1].Capture, placed)
	}
	left, _ := s.Candidates(1)
	if len(left) != 1 || left[0].Title != "vieux-gardé" {
		t.Fatalf("%+v", left)
	}
	got, _ := s.Audit(a.ID)
	if got.State != AuditDone || got.Pass != PassSelection || got.Created != 2 || got.Discarded != 1 || !got.EndedAt.Equal(auditAt) {
		t.Fatalf("%+v", got)
	}
}

func TestFinishSelectionIsAtomic(t *testing.T) {
	s := auditStore(t)
	a := candidates(t, s)
	unchanged := func() {
		t.Helper()
		tickets, _ := s.TicketsByProject(1)
		left, _ := s.Candidates(1)
		got, _ := s.Audit(a.ID)
		if len(tickets) != 0 || len(left) != 4 || got.Created != 0 || got.Discarded != 0 {
			t.Fatalf("%+v %+v %+v", tickets, left, got)
		}
	}
	full := func(int64, []byte) error { return errors.New("disque plein") }
	none := func(int64, []byte) error { return nil }
	if err := s.FinishSelection(a.ID, []int64{3, 1}, []int64{4}, full, auditAt); err == nil {
		t.Fatal("erreur de rangement ignorée")
	}
	unchanged()
	if err := s.FinishSelection(a.ID, []int64{3, 99}, nil, none, auditAt); err == nil {
		t.Fatal("candidat inconnu accepté")
	}
	unchanged()
	// A step that is not running creates nothing.
	s.ReleaseAudit(a.ID)
	if err := s.FinishSelection(a.ID, []int64{3}, nil, none, auditAt); err == nil {
		t.Fatal("sélection non prise acceptée")
	}
	unchanged()
}
