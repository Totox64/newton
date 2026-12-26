package store

import (
	"database/sql"
	"errors"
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

// A database at version 39 has no finding, keeps its usage rows and accepts the new action and the former ones.
func TestMigration040(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:39] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 39`,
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
	// The table is rebuilt: the action added by migration 038 must stay in its closed list.
	for _, action := range []string{ActEcarterDefaut, ActModifierDemande} {
		if err := add(action); err != nil {
			t.Fatal(action, err)
		}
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

func onlyFinding(t *testing.T, s *Store, ticketID int64) Finding {
	t.Helper()
	found, err := s.Findings(ticketID)
	if err != nil || len(found) != 1 {
		t.Fatal(found, err)
	}
	return found[0]
}

func countTickets(t *testing.T, s *Store) (n int) {
	t.Helper()
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tickets`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func fromFinding(s *Store, projectID, findingID int64) (Ticket, error) {
	return s.CreateTicketFromFinding(projectID, findingID, 0, false, "bug", "créé", "d", nil)
}

func cancel(t *testing.T, s *Store, ticketID int64) {
	t.Helper()
	if _, err := s.UpdateTicket(ticketID, func(x *Ticket) { x.Archived = true }); err != nil {
		t.Fatal(err)
	}
}

func TestTicketFromFindingLinksBothWays(t *testing.T) {
	s, p, origin := findingStore(t)
	put(t, s, origin.ID, "revue", false, "a")
	f := onlyFinding(t, s, origin.ID)
	if f.Created != 0 {
		t.Fatalf("%+v", f)
	}
	parent, _ := s.CreateTicket(p.ID, "feature", "parent", "d")
	auto := true
	tk, err := s.CreateTicketFromFinding(p.ID, f.ID, parent.ID, true, "feature", "titre", "desc", &auto)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Parent != parent.ID || !tk.Prio || tk.Autonomous == nil || !*tk.Autonomous || tk.Title != "titre" || tk.Kind != "feature" || tk.Step != "backlog" {
		t.Fatalf("%+v", tk)
	}
	if got := onlyFinding(t, s, origin.ID); got.Created != tk.ID {
		t.Fatalf("%+v", got)
	}
	if got, err := s.Finding(f.ID); err != nil || got.Created != tk.ID || got.TicketID != origin.ID {
		t.Fatalf("%+v %v", got, err)
	}
	if src, err := s.SourceTicket(tk.ID); err != nil || src.ID != origin.ID {
		t.Fatal(src, err)
	}
	if _, err := s.SourceTicket(origin.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	cancel(t, s, origin.ID)
	if src, err := s.SourceTicket(tk.ID); err != nil || !src.Archived {
		t.Fatal(src, err)
	}
}

// The origin is not a parent: the new ticket does not wait for it.
func TestTicketFromFindingDoesNotWaitForItsOrigin(t *testing.T) {
	s, p, origin := findingStore(t)
	put(t, s, origin.ID, "revue", false, "a")
	tk, err := fromFinding(s, p.ID, onlyFinding(t, s, origin.ID).ID)
	if err != nil || tk.Parent != 0 || tk.WaitsParent {
		t.Fatalf("%+v %v", tk, err)
	}
}

func TestFindingGivesOneTicket(t *testing.T) {
	s, p, origin := findingStore(t)
	put(t, s, origin.ID, "revue", false, "a")
	id := onlyFinding(t, s, origin.ID).ID
	first, err := fromFinding(s, p.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	before := countTickets(t, s)
	if _, err := fromFinding(s, p.ID, id); !errors.Is(err, ErrFindingTaken) || countTickets(t, s) != before {
		t.Fatal(err, countTickets(t, s))
	}
	cancel(t, s, first.ID)
	second, err := fromFinding(s, p.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := onlyFinding(t, s, origin.ID); got.Created != second.ID {
		t.Fatalf("%+v", got)
	}
}

func TestFindingOfAnotherProjectIsRefused(t *testing.T) {
	s, _, origin := findingStore(t)
	put(t, s, origin.ID, "revue", false, "a")
	other, _ := s.CreateProject("autre", "u2", "main")
	id := onlyFinding(t, s, origin.ID).ID
	for _, finding := range []int64{id, id + 1} {
		if _, err := fromFinding(s, other.ID, finding); !errors.Is(err, ErrNotFound) || countTickets(t, s) != 1 {
			t.Fatal(err)
		}
	}
}

func TestSameTitleFindingsAreIndependent(t *testing.T) {
	s, p, origin := findingStore(t)
	put(t, s, origin.ID, "revue", false, "a", "a")
	found, _ := s.Findings(origin.ID)
	if _, err := fromFinding(s, p.ID, found[0].ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Findings(origin.ID); got[1] != found[1] {
		t.Fatalf("%+v", got[1])
	}
	if err := s.SetFindingDismissed(origin.ID, found[1].ID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Findings(origin.ID); got[0].Dismissed || !got[1].Dismissed {
		t.Fatalf("%+v", got)
	}
}

func TestDismissAndRestoreAFinding(t *testing.T) {
	s, p, origin := findingStore(t)
	put(t, s, origin.ID, "revue", false, "a")
	id := onlyFinding(t, s, origin.ID).ID
	roundTrip := func() {
		t.Helper()
		before := onlyFinding(t, s, origin.ID)
		for _, on := range []bool{true, true, false, false} { // repeating a gesture changes nothing
			if err := s.SetFindingDismissed(origin.ID, id, on); err != nil {
				t.Fatal(err)
			}
			want := before
			want.Dismissed = on
			if got := onlyFinding(t, s, origin.ID); got != want {
				t.Fatalf("%+v, attendu %+v", got, want)
			}
		}
	}
	roundTrip()
	tk, err := fromFinding(s, p.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetFindingDismissed(origin.ID, id, true); !errors.Is(err, ErrFindingTaken) || onlyFinding(t, s, origin.ID).Dismissed {
		t.Fatal(err)
	}
	cancel(t, s, tk.ID)
	roundTrip()
}

func TestDismissedFindingGivesNoTicket(t *testing.T) {
	s, p, origin := findingStore(t)
	put(t, s, origin.ID, "revue", false, "a")
	id := onlyFinding(t, s, origin.ID).ID
	if err := s.SetFindingDismissed(origin.ID, id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := fromFinding(s, p.ID, id); !errors.Is(err, ErrFindingDismissed) || countTickets(t, s) != 1 {
		t.Fatal(err)
	}
	if err := s.SetFindingDismissed(origin.ID, id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := fromFinding(s, p.ID, id); err != nil {
		t.Fatal(err)
	}
}

func TestDismissingAnotherTicketsFindingIsNotFound(t *testing.T) {
	s, p, origin := findingStore(t)
	put(t, s, origin.ID, "revue", false, "a")
	other, _ := s.CreateTicket(p.ID, "bug", "autre", "d")
	id := onlyFinding(t, s, origin.ID).ID
	if err := s.SetFindingDismissed(other.ID, id, true); !errors.Is(err, ErrNotFound) || onlyFinding(t, s, origin.ID).Dismissed {
		t.Fatal(err)
	}
}

func TestDismissedFindingStaysDismissed(t *testing.T) {
	s, _, origin := findingStore(t)
	put(t, s, origin.ID, "revue", false, "a")
	id := onlyFinding(t, s, origin.ID).ID
	if err := s.SetFindingDismissed(origin.ID, id, true); err != nil {
		t.Fatal(err)
	}
	put(t, s, origin.ID, "revue", false)
	if _, err := s.UpdateTicket(origin.ID, func(x *Ticket) { x.Step = "termine" }); err != nil {
		t.Fatal(err)
	}
	if !onlyFinding(t, s, origin.ID).Dismissed {
		t.Fatal("défaut rétabli tout seul")
	}
}
