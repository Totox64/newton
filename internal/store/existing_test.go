package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

// A database at version 41 keeps its defects and usage rows, accepts the new actions and matches a new database.
func TestMigration042(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:41] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 41`,
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO findings (ticket_id, part, pass, title, description, dismissed, created_at)
			VALUES (1,'revue',2,'ancien','détail',1,'x')`,
		`INSERT INTO usage_actions (at, screen, part, action, result, project_id, ticket_id, journey, rank, clicks)
			VALUES ('2026-12-01T00:00:00Z','fiche','spec','ecarter_defaut','acceptee',1,1,'j',2,3)`,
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
	want := Finding{ID: 1, TicketID: 1, Part: "revue", Pass: 2, Title: "ancien", Description: "détail", Dismissed: true}
	if got := onlyFinding(t, s, 1); got != want {
		t.Fatalf("%+v", got)
	}
	var here, sent int
	if err := s.db.QueryRow(`SELECT here, COALESCE(sent_run_id, 0) FROM findings`).Scan(&here, &sent); err != nil || here != 0 || sent != 0 {
		t.Fatal(here, sent, err)
	}
	rows, err := s.UsageRows()
	if err != nil || len(rows) != 1 || rows[0].Action != ActEcarterDefaut || rows[0].Clicks != 3 {
		t.Fatal(rows, err)
	}
	add := func(action string) error {
		return s.AddUsage(Usage{Screen: ScreenFiche, Action: action, Result: UsageAcceptee, TicketID: 1})
	}
	for _, action := range []string{ActTraiterDefautIci, ActRetirerRapprochement, ActEcarterDefaut, ActModifierDemande} {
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

// report records one defect of the ticket which names another ticket as already being about it.
func report(t *testing.T, s *Store, ticketID, existing int64) Finding {
	t.Helper()
	if err := s.PutPart(ticketID, "revue", "texte", false, []Finding{{Title: "a", Description: "d", Existing: existing}}); err != nil {
		t.Fatal(err)
	}
	found, err := s.Findings(ticketID)
	if err != nil || len(found) == 0 {
		t.Fatal(found, err)
	}
	return found[len(found)-1]
}

func move(t *testing.T, s *Store, ticketID int64, step string) {
	t.Helper()
	if _, err := s.UpdateTicket(ticketID, func(x *Ticket) { x.Step = step }); err != nil {
		t.Fatal(err)
	}
}

func TestExistingTicketOfAFinding(t *testing.T) {
	s, p, origin := findingStore(t)
	other, err := s.CreateProject("autre", "u2", "main")
	if err != nil {
		t.Fatal(err)
	}
	foreign, _ := s.CreateTicket(other.ID, "bug", "ailleurs", "d")
	cancelled, _ := s.CreateTicket(p.ID, "bug", "annulé", "d")
	cancel(t, s, cancelled.ID)
	done, _ := s.CreateTicket(p.ID, "bug", "terminé", "d")
	move(t, s, done.ID, "termine")
	for name, id := range map[string]int64{"aucun": 0, "inexistant": 999, "négatif": -1, "autre projet": foreign.ID,
		"son propre ticket": origin.ID, "annulé": cancelled.ID, "terminé": done.ID} {
		if f := report(t, s, origin.ID, id); f.Existing != 0 || f.Title != "a" {
			t.Errorf("%s : %+v", name, f)
		}
	}
	for _, step := range []string{StepPropositions, "backlog", "specification", "developpement", "integration"} {
		tk, _ := s.CreateTicket(p.ID, "bug", step, "d")
		move(t, s, tk.ID, step)
		if f := report(t, s, origin.ID, tk.ID); f.Existing != tk.ID {
			t.Errorf("%s : %+v", step, f)
		} else if got, err := s.Finding(f.ID); err != nil || got != f {
			t.Errorf("%+v %v", got, err)
		}
	}
}

// A defect with an existing ticket has a ticket: none can be created and it cannot be set aside, until the existing
// ticket is cancelled. A done one still counts.
func TestExistingTicketCountsAsATicket(t *testing.T) {
	s, p, origin := findingStore(t)
	existing, _ := s.CreateTicket(p.ID, "bug", "déjà là", "d")
	f := report(t, s, origin.ID, existing.ID)
	taken := func() {
		t.Helper()
		before := countTickets(t, s)
		if _, err := fromFinding(s, p.ID, f.ID); !errors.Is(err, ErrFindingTaken) || countTickets(t, s) != before {
			t.Fatal(err)
		}
		if err := s.SetFindingDismissed(origin.ID, f.ID, true); !errors.Is(err, ErrFindingTaken) {
			t.Fatal(err)
		}
	}
	taken()
	move(t, s, existing.ID, "termine")
	taken()
	cancel(t, s, existing.ID)
	if got := onlyFinding(t, s, origin.ID); got.Existing != existing.ID {
		t.Fatalf("le ticket annulé n'est plus connu : %+v", got)
	}
	if err := s.SetFindingDismissed(origin.ID, f.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFindingDismissed(origin.ID, f.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := fromFinding(s, p.ID, f.ID); err != nil {
		t.Fatal(err)
	}
}

func TestUnlinkFinding(t *testing.T) {
	s, p, origin := findingStore(t)
	existing, _ := s.CreateTicket(p.ID, "bug", "déjà là", "d")
	f := report(t, s, origin.ID, existing.ID)
	for _, c := range [][2]int64{{existing.ID, f.ID}, {origin.ID, f.ID + 1}} {
		if err := s.UnlinkFinding(c[0], c[1]); !errors.Is(err, ErrNotFound) || onlyFinding(t, s, origin.ID).Existing != existing.ID {
			t.Fatal(c, err)
		}
	}
	for range 2 { // repeating the gesture changes nothing
		if err := s.UnlinkFinding(origin.ID, f.ID); err != nil {
			t.Fatal(err)
		}
		if got := onlyFinding(t, s, origin.ID); got.Existing != 0 {
			t.Fatalf("%+v", got)
		}
	}
	if _, err := fromFinding(s, p.ID, f.ID); err != nil {
		t.Fatal(err)
	}
}
