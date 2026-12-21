package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

var auditAt = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

func auditStore(t *testing.T) *Store {
	t.Helper()
	s := openStore(t, filepath.Join(t.TempDir(), "newton.db"))
	for _, name := range []string{"newton", "autre"} {
		if _, err := s.CreateProject(name, name, "main"); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func newAudit(t *testing.T, s *Store) Audit {
	t.Helper()
	a, ok, err := s.CreateAudit(1, false, auditAt)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	return a
}

func claim(t *testing.T, s *Store, id int64) {
	t.Helper()
	if ok, err := s.ClaimAudit(id); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestMigration015KeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:14] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 14`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO usage_actions (at, screen, action, result, project_id, clicks) VALUES ('2026-12-20T10:00:00Z','kanban','valider_proposition','acceptee',1,3)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s := openStore(t, path)
	rows, err := s.UsageRows()
	if err != nil || len(rows) != 1 || rows[0].Action != ActValiderProposition || rows[0].Clicks != 3 {
		t.Fatalf("%+v %v", rows, err)
	}
	for _, a := range []string{ActLancerAudit, ActRelancerAudit, ActAbandonnerAudit} {
		if err := s.AddUsage(Usage{Screen: ScreenKanban, Action: a, Result: UsageAcceptee}); err != nil {
			t.Error(a, err)
		}
	}
	fresh := openStore(t, filepath.Join(t.TempDir(), "neuve.db"))
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schémas différents :\n%v\n%v", a, b)
	}
}

func TestOnlyOneOpenAudit(t *testing.T) {
	s := auditStore(t)
	a := newAudit(t, s)
	if a.State != AuditIdle || a.Pass != PassFiabilite || a.ProjectID != 1 || a.Auto || !a.StartedAt.Equal(auditAt) || !a.EndedAt.IsZero() {
		t.Fatalf("%+v", a)
	}
	// Ouvert en attente, en cours ou arrêté : aucun second audit, même sur un autre projet.
	for _, step := range []func(){
		func() {},
		func() { claim(t, s, a.ID) },
		func() { s.FailPass(a.ID, "x", false, auditAt) },
	} {
		step()
		if _, ok, err := s.CreateAudit(2, true, auditAt); ok || err != nil {
			t.Fatal("second audit", ok, err)
		}
		if got, ok, err := s.OpenAudit(); !ok || err != nil || got.ID != a.ID {
			t.Fatal(got, ok, err)
		}
	}
	if ok, err := s.AbandonAudit(a.ID, auditAt); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, ok, _ := s.OpenAudit(); ok {
		t.Fatal("un audit abandonné reste ouvert")
	}
	if _, ok, err := s.CreateAudit(1, false, auditAt); !ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestFinishPassAdvances(t *testing.T) {
	s := auditStore(t)
	a := newAudit(t, s)
	claim(t, s, a.ID)
	if ok, _ := s.ClaimAudit(a.ID); ok {
		t.Fatal("pris deux fois")
	}
	s.FailPass(a.ID, "x", true, auditAt)
	claim(t, s, a.ID)
	props := []NewProposal{{Kind: "bug", Title: "t1", Description: "d"}, {Kind: "feature", Title: "t2", Description: "d"}}
	if err := s.FinishPass(a.ID, props, 1, false, auditAt); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Audit(a.ID)
	if got.State != AuditIdle || got.Pass != PassUsage || got.Tries != 0 || got.Error != "" || got.Created != 2 || got.Discarded != 1 || !got.EndedAt.IsZero() {
		t.Fatalf("%+v", got)
	}
	tickets, _ := s.TicketsByProject(1)
	if len(tickets) != 2 || tickets[0].Title != "t1" || tickets[0].Step != StepPropositions || tickets[0].Origin != (Origin{Audit: fmt.Sprint(a.ID), Pass: "fiabilité"}) {
		t.Fatalf("%+v", tickets)
	}
	// Plafond : l'audit se clôt, la passe reste la dernière jouée.
	claim(t, s, a.ID)
	if err := s.FinishPass(a.ID, nil, 0, true, auditAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Audit(a.ID)
	if got.State != AuditDone || got.Pass != PassUsage || !got.EndedAt.Equal(auditAt.Add(time.Hour)) {
		t.Fatalf("%+v", got)
	}
	// Après la dernière passe, l'audit est terminé.
	b := newAudit(t, s)
	for range AuditPasses {
		claim(t, s, b.ID)
		if err := s.FinishPass(b.ID, nil, 0, false, auditAt); err != nil {
			t.Fatal(err)
		}
	}
	got, _ = s.Audit(b.ID)
	last, ok, _ := s.LastAudit(1)
	if got.State != AuditDone || got.Pass != PassErgonomie || !ok || last.ID != b.ID {
		t.Fatalf("%+v %+v", got, last)
	}
	if _, ok, _ := s.LastAudit(2); ok {
		t.Fatal("audit d'un autre projet")
	}
}

func TestFinishPassIsAtomic(t *testing.T) {
	s := auditStore(t)
	a := newAudit(t, s)
	claim(t, s, a.ID)
	err := s.FinishPass(a.ID, []NewProposal{{Kind: "bug", Title: "bon", Description: "d"}, {Kind: "autre", Title: "mauvais"}}, 0, false, auditAt)
	if err == nil {
		t.Fatal("type invalide accepté")
	}
	tickets, _ := s.TicketsByProject(1)
	got, _ := s.Audit(a.ID)
	if len(tickets) != 0 || got.State != AuditRunning || got.Created != 0 {
		t.Fatalf("%+v %+v", tickets, got)
	}
	// Une passe qui n'est pas en cours ne crée rien.
	s.ReleaseAudit(a.ID)
	if err := s.FinishPass(a.ID, []NewProposal{{Kind: "bug", Title: "t", Description: "d"}}, 0, false, auditAt); err == nil {
		t.Fatal("passe non prise acceptée")
	}
}

func TestRetryAndAbandonOnlyWhenFailed(t *testing.T) {
	s := auditStore(t)
	a := newAudit(t, s)
	refused := func() {
		t.Helper()
		if ok, _ := s.RetryAudit(a.ID); ok {
			t.Error("relance acceptée")
		}
		if ok, _ := s.AbandonAudit(a.ID, auditAt); ok {
			t.Error("abandon accepté")
		}
	}
	refused()
	claim(t, s, a.ID)
	refused()
	s.FinishPass(a.ID, []NewProposal{{Kind: "bug", Title: "t", Description: "d"}}, 2, false, auditAt)
	claim(t, s, a.ID)
	s.FailPass(a.ID, "boum", true, auditAt)
	got, _ := s.Audit(a.ID)
	if got.State != AuditIdle || got.Tries != 1 || got.Error != "boum" {
		t.Fatalf("%+v", got)
	}
	claim(t, s, a.ID)
	s.FailPass(a.ID, "boum 2", false, auditAt)
	got, _ = s.Audit(a.ID)
	if got.State != AuditFailed || got.Error != "boum 2" || !got.EndedAt.Equal(auditAt) {
		t.Fatalf("%+v", got)
	}
	if ok, err := s.RetryAudit(a.ID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	got, _ = s.Audit(a.ID)
	if got.State != AuditIdle || got.Pass != PassUsage || got.Tries != 0 || got.Error != "" || got.Created != 1 || got.Discarded != 2 || !got.EndedAt.IsZero() {
		t.Fatalf("%+v", got)
	}
}

func TestInterruptRunningReleasesAudit(t *testing.T) {
	s := auditStore(t)
	s.CreateSubscription("a", "tok")
	a := newAudit(t, s)
	claim(t, s, a.ID)
	s.FailPass(a.ID, "x", true, auditAt)
	claim(t, s, a.ID)
	run, _ := s.StartProjectRun(1, 1, "auditeur", "opus")
	if err := s.AddAuditRun(a.ID, run.ID, PassFiabilite); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InterruptRunning(); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Audit(a.ID)
	if got.State != AuditIdle || got.Tries != 1 || got.Pass != PassFiabilite {
		t.Fatalf("%+v", got)
	}
	m, err := s.AuditRuns(1)
	if err != nil || m[run.ID] != (AuditRun{Audit: a.ID, Pass: PassFiabilite}) {
		t.Fatal(m, err)
	}
}
