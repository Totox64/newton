package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

// Une base en version 15 avec un audit et ses exécutions migre sans perte, et accepte la passe ergonomie.
func TestMigration016KeepsAudits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:15] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 15`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','tok','x')`,
		`INSERT INTO runs (project_id, subscription_id, agent, model, status, started_at) VALUES (1,1,'auditeur','opus','done','x')`,
		`INSERT INTO audits (project_id, auto, state, pass, tries, error, created, discarded, started_at) VALUES (1,1,'failed','tokens',1,'boum',2,3,42)`,
		`INSERT INTO audit_runs (run_id, audit_id, pass) VALUES (1,1,'tokens')`,
		`INSERT INTO tickets (project_id, kind, title, description, step, created_at) VALUES (1,'bug','t','d','propositions','x')`,
		`INSERT INTO proposals (ticket_id, origin_audit, origin_pass) VALUES (1,'1','tokens')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()

	s := openStore(t, path)
	a, err := s.Audit(1)
	if err != nil || !a.Auto || a.State != AuditFailed || a.Pass != PassTokens || a.Tries != 1 || a.Error != "boum" || a.Created != 2 || a.Discarded != 3 || a.StartedAt.UnixNano() != 42 {
		t.Fatalf("%+v %v", a, err)
	}
	runs, err := s.AuditRuns(1)
	if err != nil || runs[1] != (AuditRun{Audit: 1, Pass: PassTokens}) {
		t.Fatal(runs, err)
	}
	if _, err := s.db.Exec(`UPDATE audits SET pass = 'ergonomie'`); err != nil {
		t.Fatal(err)
	}
	tk, err := s.Ticket(1)
	if err != nil || tk.Capture != "" || tk.Origin.Pass != "tokens" {
		t.Fatalf("%+v %v", tk, err)
	}
	fresh := openStore(t, filepath.Join(t.TempDir(), "neuve.db"))
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schémas différents :\n%v\n%v", a, b)
	}
}

func TestErgonomieIsTheLastPass(t *testing.T) {
	if got := fmt.Sprint(AuditPasses); got != "[fiabilite usage tokens ergonomie]" {
		t.Fatal(got)
	}
	s := auditStore(t)
	a := newAudit(t, s)
	for _, pass := range AuditPasses {
		got, _ := s.Audit(a.ID)
		if got.Pass != pass || got.State != AuditIdle {
			t.Fatalf("%s attendue : %+v", pass, got)
		}
		claim(t, s, a.ID)
		if err := s.FinishPass(a.ID, nil, 0, false, auditAt); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.Audit(a.ID); got.State != AuditDone || got.Pass != PassErgonomie {
		t.Fatalf("%+v", got)
	}
	// Plafond atteint avant la dernière : l'audit se clôt sans la jouer.
	b := newAudit(t, s)
	for range 2 {
		claim(t, s, b.ID)
		s.FinishPass(b.ID, nil, 0, false, auditAt)
	}
	claim(t, s, b.ID)
	s.FinishPass(b.ID, nil, 0, true, auditAt)
	if got, _ := s.Audit(b.ID); got.State != AuditDone || got.Pass != PassTokens {
		t.Fatalf("%+v", got)
	}
}

// Attach reçoit le numéro de la proposition et range sa capture ; son erreur n'en crée aucune.
func TestFinishPassAttachesCapture(t *testing.T) {
	s := auditStore(t)
	a := newAudit(t, s)
	claim(t, s, a.ID)
	var got []int64
	attach := func(id int64) error { got = append(got, id); return nil }
	bad := []NewProposal{{Kind: "bug", Title: "a", Description: "d", Attach: attach},
		{Kind: "bug", Title: "b", Description: "d", Attach: func(int64) error { return errors.New("disque plein") }}}
	if err := s.FinishPass(a.ID, bad, 0, false, auditAt); err == nil {
		t.Fatal("erreur d'Attach ignorée")
	}
	tickets, _ := s.TicketsByProject(1)
	if x, _ := s.Audit(a.ID); len(tickets) != 0 || x.State != AuditRunning || x.Created != 0 {
		t.Fatalf("%+v %+v", tickets, x)
	}
	got = nil
	if err := s.FinishPass(a.ID, []NewProposal{{Kind: "bug", Title: "a", Description: "d", Attach: attach}, {Kind: "bug", Title: "sans", Description: "d"}}, 0, false, auditAt); err != nil {
		t.Fatal(err)
	}
	tickets, _ = s.TicketsByProject(1)
	if len(tickets) != 2 || fmt.Sprint(got) != fmt.Sprint([]int64{tickets[0].ID}) || tickets[0].Capture != CaptureName || tickets[1].Capture != "" {
		t.Fatal(got, tickets)
	}
	// Elle reste après validation et après rejet.
	s.AcceptProposal(tickets[0].ID)
	if tk, _ := s.Ticket(tickets[0].ID); tk.Capture != CaptureName {
		t.Fatalf("%+v", tk)
	}
}
