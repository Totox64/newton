package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// openFresh really runs the migrations: migration tests compare an upgraded database with a new one.
func openFresh(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func openStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := OpenSeededForTest(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// Une base en version 13 passe en version 14 sans rien perdre, et son schéma est celui d'une base neuve.
func TestMigration014KeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:13] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 13`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, step, state, created_at) VALUES (1,'bug','a','d','backlog','idle','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, step, state, created_at) VALUES (1,'bug','b','d','specification','validation','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, step, state, created_at) VALUES (1,'feature','c','d','termine','idle','x')`,
		`INSERT INTO usage_actions (at, screen, action, result, project_id, ticket_id, clicks) VALUES ('2026-12-20T10:00:00Z','fiche','valider','acceptee',1,2,3)`,
		`INSERT INTO usage_actions (at, screen, part, action, result) VALUES ('2026-12-20T11:00:00Z','fiche','spec','ouvrir_ecran','refusee')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	snap := func(db *sql.DB) string {
		var out string
		for _, q := range []string{
			`SELECT id, project_id, kind, title, description, step, state, position, archived FROM tickets ORDER BY id`,
			`SELECT * FROM usage_actions ORDER BY id`,
		} {
			rows, err := db.Query(q)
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
				out += fmt.Sprintln(vals...)
			}
			rows.Close()
		}
		return out
	}
	before := snap(db)
	db.Close()

	s := openStore(t, path)
	if after := snap(s.db); after != before {
		t.Fatalf("données changées :\n%s\n---\n%s", before, after)
	}
	if tk, err := s.Ticket(2); err != nil || tk.Origin != (Origin{}) || tk.State != "validation" {
		t.Fatalf("%+v %v", tk, err)
	}
	if p, _ := s.Project(1); p.IsNewton {
		t.Fatal("projet marqué Newton par la migration")
	}
	for _, a := range []string{ActValiderProposition, ActRejeterProposition} {
		if err := s.AddUsage(Usage{Screen: ScreenKanban, Action: a, Result: UsageAcceptee}); err != nil {
			t.Fatal(a, err)
		}
	}
	fresh := openFresh(t, filepath.Join(t.TempDir(), "neuve.db"))
	if a, b := dumpSchema(t, s.db), dumpSchema(t, fresh.db); fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatalf("schémas différents :\n%v\n%v", a, b)
	}
}

func TestProposalOriginAndDecisions(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "newton.db"))
	p, _ := s.CreateProject("p", "u", "main")
	origin := Origin{Audit: "7", Pass: "Mesures"}

	plain, _ := s.CreateTicket(p.ID, "bug", "ordinaire", "d")
	if plain.Step != "backlog" || plain.Origin != (Origin{}) {
		t.Fatalf("%+v", plain)
	}
	a, err := s.CreateProposal(p.ID, "feature", "A", "desc A", origin)
	if err != nil || a.Step != StepPropositions || a.State != "idle" || a.Origin != origin || a.Kind != "feature" || a.Title != "A" || a.Description != "desc A" {
		t.Fatalf("%+v %v", a, err)
	}
	// L'origine ne se change pas.
	s.UpdateTicket(a.ID, func(x *Ticket) { x.Origin = Origin{} })
	// Passée en premier, une proposition validée arrive quand même en dernier du Backlog.
	s.MoveFirst(a.ID)
	if ok, err := s.AcceptProposal(a.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	all, _ := s.TicketsByProject(p.ID)
	if len(all) != 2 || all[1].ID != a.ID || all[1].Step != "backlog" || all[1].State != "idle" || all[1].Origin != origin {
		t.Fatalf("%+v", all)
	}

	b, _ := s.CreateProposal(p.ID, "bug", "B", "desc B", origin)
	if ok, err := s.RejectProposal(b.ID, "pas utile"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	got, err := s.Ticket(b.ID)
	if err != nil || !got.Archived || got.Origin != origin || got.Step != StepPropositions {
		t.Fatalf("%+v %v", got, err)
	}
	if list, _ := s.ArchivedWithBranch(); len(list) != 0 {
		t.Fatalf("nettoyage distant demandé : %+v", list)
	}

	// Ni un ticket ordinaire, ni une proposition déjà validée ou rejetée.
	for _, id := range []int64{plain.ID, a.ID, b.ID, 999} {
		before, _ := s.Ticket(id)
		if ok, err := s.AcceptProposal(id); err != nil || ok {
			t.Fatal("validation acceptée", id, ok, err)
		}
		if ok, err := s.RejectProposal(id, "autre"); err != nil || ok {
			t.Fatal("rejet accepté", id, ok, err)
		}
		if after, _ := s.Ticket(id); after != before {
			t.Fatalf("ticket changé : %+v -> %+v", before, after)
		}
	}
}

func TestRejections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	s := openStore(t, path)
	p, _ := s.CreateProject("p", "u", "main")
	other, _ := s.CreateProject("q", "v", "main")

	first, _ := s.CreateProposal(p.ID, "bug", "premier", "d1", Origin{Audit: "1", Pass: "Code"})
	second, _ := s.CreateProposal(p.ID, "feature", "second", "d2", Origin{Audit: "2", Pass: "Usage"})
	accepted, _ := s.CreateProposal(p.ID, "bug", "validée puis annulée", "d", Origin{})
	s.CreateProposal(p.ID, "bug", "en attente", "d", Origin{})
	cancelled, _ := s.CreateTicket(p.ID, "bug", "annulé", "d")
	elsewhere, _ := s.CreateProposal(other.ID, "bug", "ailleurs", "d", Origin{})

	s.UpdateTicket(cancelled.ID, func(x *Ticket) { x.Archived = true })
	s.AcceptProposal(accepted.ID)
	s.UpdateTicket(accepted.ID, func(x *Ticket) { x.Archived = true })
	s.RejectProposal(first.ID, "motif 1")
	s.RejectProposal(second.ID, "motif 2")
	s.RejectProposal(elsewhere.ID, "motif 3")

	check := func(s *Store) {
		t.Helper()
		got, err := s.Rejections(p.ID)
		if err != nil || len(got) != 2 {
			t.Fatalf("%+v %v", got, err)
		}
		r := got[0]
		if r.Title != "second" || r.Description != "d2" || r.Reason != "motif 2" || r.Origin != (Origin{Audit: "2", Pass: "Usage"}) || r.At.IsZero() {
			t.Fatalf("%+v", r)
		}
		if got[1].Title != "premier" || got[1].Reason != "motif 1" || got[1].At.After(r.At) {
			t.Fatalf("%+v", got[1])
		}
	}
	check(s)
	s.Close()
	check(openStore(t, path))
}

func TestSetNewton(t *testing.T) {
	s := openStore(t, filepath.Join(t.TempDir(), "newton.db"))
	p, _ := s.CreateProject("p", "u", "main")
	for _, on := range []bool{true, false} {
		if err := s.SetNewton(p.ID, on); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Project(p.ID); got.IsNewton != on {
			t.Fatal(on, got.IsNewton)
		}
	}
}
