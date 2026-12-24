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
	fresh := openFresh(t, filepath.Join(t.TempDir(), "neuve.db"))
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

// found builds the candidates of a pass.
func found(titles ...string) []Candidate {
	var out []Candidate
	for _, title := range titles {
		out = append(out, Candidate{Kind: "bug", Title: title, Description: "d"})
	}
	return out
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
	// Seven candidates, more than an audit can create: all are kept and nothing is proposed yet.
	if err := s.FinishPass(a.ID, found("t1", "t2", "t3", "t4", "t5", "t6", "t7"), auditAt); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Audit(a.ID)
	if got.State != AuditIdle || got.Pass != PassUsage || got.Tries != 0 || got.Error != "" || got.Created != 0 || got.Discarded != 0 || !got.EndedAt.IsZero() {
		t.Fatalf("%+v", got)
	}
	tickets, _ := s.TicketsByProject(1)
	cands, _ := s.Candidates(1)
	if len(tickets) != 0 || len(cands) != 7 || cands[0].Title != "t1" || cands[0].Audit != a.ID || cands[0].Pass != PassFiabilite {
		t.Fatalf("%+v %+v", tickets, cands)
	}
	// After the last pass, the audit goes to the selection.
	for range 3 {
		claim(t, s, a.ID)
		if err := s.FinishPass(a.ID, nil, auditAt); err != nil {
			t.Fatal(err)
		}
	}
	got, _ = s.Audit(a.ID)
	if got.State != AuditIdle || got.Pass != PassSelection || !got.EndedAt.IsZero() {
		t.Fatalf("%+v", got)
	}
	// Nothing found and an empty reserve: the audit ends without a selection.
	s.db.Exec(`DELETE FROM audit_candidates`)
	s.db.Exec(`UPDATE audits SET state = 'done'`)
	b := newAudit(t, s)
	for range AuditPasses {
		claim(t, s, b.ID)
		if err := s.FinishPass(b.ID, nil, auditAt); err != nil {
			t.Fatal(err)
		}
	}
	got, _ = s.Audit(b.ID)
	last, ok, _ := s.LastAudit(1)
	if got.State != AuditDone || got.Pass != PassErgonomie || !got.EndedAt.Equal(auditAt) || !ok || last.ID != b.ID {
		t.Fatalf("%+v %+v", got, last)
	}
	if _, ok, _ := s.LastAudit(2); ok {
		t.Fatal("audit d'un autre projet")
	}
}

// A reserve left by an earlier audit is enough to go to the selection.
func TestFinishPassSelectsOnReserveAlone(t *testing.T) {
	s := auditStore(t)
	a := newAudit(t, s)
	claim(t, s, a.ID)
	s.FinishPass(a.ID, found("vieux"), auditAt)
	s.db.Exec(`UPDATE audits SET state = 'abandoned'`)
	b := newAudit(t, s)
	for range AuditPasses {
		claim(t, s, b.ID)
		s.FinishPass(b.ID, nil, auditAt)
	}
	if got, _ := s.Audit(b.ID); got.State != AuditIdle || got.Pass != PassSelection {
		t.Fatalf("%+v", got)
	}
}

func TestFinishPassIsAtomic(t *testing.T) {
	s := auditStore(t)
	a := newAudit(t, s)
	claim(t, s, a.ID)
	err := s.FinishPass(a.ID, []Candidate{{Kind: "bug", Title: "bon", Description: "d"}, {Kind: "autre", Title: "mauvais"}}, auditAt)
	if err == nil {
		t.Fatal("type invalide accepté")
	}
	cands, _ := s.Candidates(1)
	got, _ := s.Audit(a.ID)
	if len(cands) != 0 || got.State != AuditRunning || got.Pass != PassFiabilite {
		t.Fatalf("%+v %+v", cands, got)
	}
	// A pass that is not running keeps nothing.
	s.ReleaseAudit(a.ID)
	if err := s.FinishPass(a.ID, found("t"), auditAt); err == nil {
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
	s.FinishPass(a.ID, found("t"), auditAt)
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
	cands, _ := s.Candidates(1)
	if got.State != AuditIdle || got.Pass != PassUsage || got.Tries != 0 || got.Error != "" || len(cands) != 1 || !got.EndedAt.IsZero() {
		t.Fatalf("%+v %+v", got, cands)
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

// reserve leaves one candidate of the project in reserve, through an abandoned audit.
func reserve(t *testing.T, s *Store, projectID int64) {
	t.Helper()
	a, ok, err := s.CreateAudit(projectID, false, auditAt)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	claim(t, s, a.ID)
	if err := s.FinishPass(a.ID, found("réservé"), auditAt); err != nil {
		t.Fatal(err)
	}
	claim(t, s, a.ID)
	if err := s.FailPass(a.ID, "x", false, auditAt); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.AbandonAudit(a.ID, auditAt); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestCreateSelection(t *testing.T) {
	s := auditStore(t)
	refused := func(why string) {
		t.Helper()
		if _, ok, err := s.CreateSelection(1, auditAt); err != nil || ok {
			t.Fatal(why, ok, err)
		}
	}
	refused("réserve vide")
	reserve(t, s, 2)
	refused("réserve d'un autre projet")
	if n, err := s.ReserveCount(1); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	reserve(t, s, 1)
	if n, err := s.ReserveCount(1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	a := newAudit(t, s)
	refused("audit en attente")
	claim(t, s, a.ID)
	refused("audit en cours")
	if err := s.FailPass(a.ID, "x", false, auditAt); err != nil {
		t.Fatal(err)
	}
	refused("audit arrêté")
	if ok, err := s.AbandonAudit(a.ID, auditAt); err != nil || !ok {
		t.Fatal(ok, err)
	}

	got, ok, err := s.CreateSelection(1, auditAt)
	if err != nil || !ok || !got.SelectionOnly || got.Auto || got.State != AuditIdle || got.Pass != PassSelection || got.ProjectID != 1 || !got.WithSelection {
		t.Fatalf("%+v %v %v", got, ok, err)
	}
	refused("sélection déjà ouverte")
	if _, ok, err := s.CreateAudit(1, false, auditAt); err != nil || ok {
		t.Fatal("audit créé pendant une sélection seule", ok, err)
	}
	if last, _, err := s.LastAudit(1); err != nil || last.ID != got.ID {
		t.Fatal(last.ID, err)
	}
	if full, ok, err := s.LastFullAudit(1); err != nil || !ok || full.ID != a.ID {
		t.Fatal(full.ID, ok, err)
	}
	sub, err := s.CreateSubscription("perso", "tok")
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.StartProjectRun(1, sub.ID, "auditeur", "opus")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddAuditRun(got.ID, run.ID, PassSelection); err != nil {
		t.Fatal(err)
	}
	runs, err := s.AuditRuns(1)
	if err != nil || runs[run.ID] != (AuditRun{Audit: got.ID, Pass: PassSelection, SelectionOnly: true}) {
		t.Fatal(runs, err)
	}
}
