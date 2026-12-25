package store

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
)

// findingStore is a database with one project and one ticket.
func findingStore(t *testing.T) (*Store, Project, Ticket) {
	t.Helper()
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, err := s.CreateProject("p", "u", "main")
	if err != nil {
		t.Fatal(err)
	}
	tk, err := s.CreateTicket(p.ID, "feature", "origine", "d")
	if err != nil {
		t.Fatal(err)
	}
	return s, p, tk
}

func put(t *testing.T, s *Store, ticketID int64, part string, replace bool, titles ...string) {
	t.Helper()
	var found []Finding
	for _, title := range titles {
		found = append(found, Finding{Title: title, Description: "description de " + title})
	}
	if err := s.PutPart(ticketID, part, "texte", replace, found); err != nil {
		t.Fatal(err)
	}
}

// summary lists the findings of a ticket as "title part pass".
func summary(t *testing.T, s *Store, ticketID int64) []string {
	t.Helper()
	found, err := s.Findings(ticketID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range found {
		if f.ID == 0 || f.TicketID != ticketID || f.Description != "description de "+f.Title || f.Dismissed {
			t.Fatalf("défaut mal relu : %+v", f)
		}
		out = append(out, f.Title+" "+f.Part+" "+string(rune('0'+f.Pass)))
	}
	return out
}

func wantFindings(t *testing.T, s *Store, ticketID int64, want ...string) {
	t.Helper()
	if got := summary(t, s, ticketID); !reflect.DeepEqual(got, want) {
		t.Fatalf("défauts : %q, attendu %q", got, want)
	}
}

func TestPutPartRecordsFindings(t *testing.T) {
	s, _, tk := findingStore(t)
	put(t, s, tk.ID, "spec", false)
	wantFindings(t, s, tk.ID)
	put(t, s, tk.ID, "developpement", false, "a")
	wantFindings(t, s, tk.ID, "a developpement 1")
	put(t, s, tk.ID, "revue", false, "b", "c")
	wantFindings(t, s, tk.ID, "a developpement 1", "b revue 1", "c revue 1")
	if got, _ := s.Sections(tk.ID); got["revue"] != "texte" {
		t.Fatal(got)
	}
}

func TestFindingsStayThroughLaterPasses(t *testing.T) {
	s, _, tk := findingStore(t)
	put(t, s, tk.ID, "revue", false, "a")
	put(t, s, tk.ID, "revue", false, "b")
	wantFindings(t, s, tk.ID, "a revue 1", "b revue 2")
	if err := s.DeleteSections(tk.ID, "revue"); err != nil {
		t.Fatal(err)
	}
	wantFindings(t, s, tk.ID, "a revue 1", "b revue 2")
	put(t, s, tk.ID, "revue", false, "c")
	wantFindings(t, s, tk.ID, "a revue 1", "b revue 2", "c revue 3")
}

// The runs of a split realisation all write the same pass.
func TestReplacingAPartKeepsThePass(t *testing.T) {
	s, _, tk := findingStore(t)
	put(t, s, tk.ID, "developpement", true, "a")
	put(t, s, tk.ID, "developpement", true, "b")
	wantFindings(t, s, tk.ID, "a developpement 1", "b developpement 1")
}

func TestPartNotWrittenWhenAFindingFails(t *testing.T) {
	s, _, tk := findingStore(t)
	put(t, s, tk.ID, "spec", false)
	err := s.PutPart(tk.ID, "spec", "nouveau", false, []Finding{{Title: "a", Description: "d"}, {Title: "", Description: "d"}})
	if err == nil {
		t.Fatal("un défaut sans titre est accepté")
	}
	if got, _ := s.Sections(tk.ID); got["spec"] != "texte" {
		t.Fatal(got)
	}
	if passes, _ := s.Passes(tk.ID); len(passes["spec"]) != 1 {
		t.Fatal(passes)
	}
	wantFindings(t, s, tk.ID)
}

// A database at version 36 has no finding, keeps its usage rows and accepts the new action.
func TestMigration037(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:36] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 36`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO sections (ticket_id, part, content, updated_at) VALUES (1,'spec','ancien','2026-12-01T00:00:00Z')`,
		`INSERT INTO usage_actions (at, screen, part, action, result, project_id, ticket_id, journey, rank, clicks)
			VALUES ('2026-12-01T00:00:00Z','fiche','spec','valider','acceptee',1,1,'j',2,3)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if found, err := s.Findings(1); err != nil || len(found) != 0 {
		t.Fatal(found, err)
	}
	rows, err := s.UsageRows()
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if u := rows[0]; u.Action != ActValider || u.Part != "spec" || u.TicketID != 1 || u.Journey != "j" || u.Rank != 2 || u.Clicks != 3 {
		t.Fatalf("%+v", u)
	}
	add := func(action string) error {
		return s.AddUsage(Usage{Screen: ScreenFiche, Action: action, Result: UsageAcceptee, TicketID: 1})
	}
	if err := add(ActEcarterDefaut); err != nil {
		t.Fatal(err)
	}
	if err := add("inconnue"); err == nil {
		t.Fatal("action inconnue acceptée")
	}

	fresh, err := Open(filepath.Join(t.TempDir(), "neuve.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if got, want := schemaOf(t, s), schemaOf(t, fresh); !reflect.DeepEqual(got, want) {
		t.Fatalf("schémas différents :\n%q\n%q", got, want)
	}
}

func schemaOf(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT name || ' ' || COALESCE(sql, '') FROM sqlite_master ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}
