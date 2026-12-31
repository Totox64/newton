package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestMigration041KeepsEventsLaunchesAndReturns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "newton.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	const before = 40
	for _, m := range migrations[:before] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		fmt.Sprintf(`PRAGMA user_version = %d`, before),
		`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES ('p','u','main','x')`,
		`INSERT INTO subscriptions (name, token, created_at) VALUES ('a','tok','x')`,
		`INSERT INTO tickets (project_id, kind, title, description, created_at) VALUES (1,'bug','t','d','x')`,
		`INSERT INTO runs (project_id, ticket_id, subscription_id, agent, model, status, started_at) VALUES (1,1,1,'developpeur','opus','done','x')`,
		`INSERT INTO run_launches (run_id, cause, motive) VALUES (1,'conflit anticipé','normal')`,
		`INSERT INTO ticket_returns (id, ticket_id, origin, run_id, at) VALUES (7,1,'ci',1,'2026-12-20T10:00:00Z')`,
		`INSERT INTO events (id, at, kind, message, project_id, ticket_id, run_id, subscription_id)
			VALUES (9,'2026-12-20T10:00:00Z','relance_ci','m',1,1,1,1)`,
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
	if r, err := s.Run(1); err != nil || r.Cause != CauseEarlyConflict || r.Motive != MotiveNormal {
		t.Fatalf("%v %+v", err, r)
	}
	if rs, err := s.Returns(1); err != nil || len(rs) != 1 || rs[0].ID != 7 || rs[0].Origin != ReturnCI || rs[0].RunID != 1 {
		t.Fatalf("%v %+v", err, rs)
	}
	want := Event{ID: 9, At: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC), Kind: EventRelanceCI, Message: "m",
		ProjectID: 1, TicketID: 1, RunID: 1, SubscriptionID: 1}
	if es, err := s.Events(); err != nil || len(es) != 1 || es[0] != want {
		t.Fatalf("%v %+v", err, es)
	}
	var indexes int
	s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index'
		AND name IN ('events_at', 'ticket_returns_ticket', 'ticket_returns_at')`).Scan(&indexes)
	if indexes != 3 {
		t.Fatal("index perdus :", indexes)
	}
}

func seededTicket(t *testing.T) (*Store, Ticket) {
	t.Helper()
	s, err := OpenSeededForTest(filepath.Join(t.TempDir(), "newton.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, _ := s.CreateProject("p", "u", "main")
	tk, err := s.CreateTicket(p.ID, "bug", "t", "d")
	if err != nil {
		t.Fatal(err)
	}
	return s, tk
}

func TestPRReviewValuesAreAccepted(t *testing.T) {
	s, tk := seededTicket(t)
	sub, _ := s.CreateSubscription("a", "tok")
	if CauseDiscussion != "discussion" || ReturnDiscussion != CauseDiscussion {
		t.Fatal("« tokens --par cause » range un retour dans le groupe qui porte le nom de son origine")
	}
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.Cause, x.Motive = CauseDiscussion, MotiveNormal }); err != nil {
		t.Fatal(err)
	}
	if r, err := s.StartRun(tk.ID, sub.ID, "developpeur", "opus"); err != nil || r.Cause != CauseDiscussion {
		t.Fatalf("%v %+v", err, r)
	}
	if err := s.AddReturn(tk.ID, ReturnDiscussion, 0); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{EventFusionAutoRefusee, EventRetourDiscussion} {
		if err := s.AddEvent(Event{Kind: kind, TicketID: tk.ID, Message: "m"}); err != nil {
			t.Fatal(kind, err)
		}
	}
	if err := s.AddEvent(Event{Kind: "autre", TicketID: tk.ID, Message: "m"}); err == nil {
		t.Fatal("type d'événement hors liste accepté")
	}
	if err := s.AddReturn(tk.ID, "autre", 0); err == nil {
		t.Fatal("origine hors liste acceptée")
	}
}

func TestPullFieldsSurviveUpdates(t *testing.T) {
	s, tk := seededTicket(t)
	if tk.AutoMergeRefusal != "" || tk.PRReady != "" || tk.Threads != "" || tk.Threads.List() != nil {
		t.Fatalf("%+v", tk)
	}
	threads := []ReviewThread{{ID: "T1", LastID: "C2", Where: "a.go:3",
		Messages: []ReviewMessage{{Author: "ana", Text: "pourquoi ?\nvraiment"}, {Author: "bot", Text: "> cité"}},
		Reply:    "corrigé", Answered: true}}
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) {
		x.AutoMergeRefusal, x.PRReady, x.Threads = "refusé", "verte", NewReviewThreads(threads)
	}); err != nil {
		t.Fatal(err)
	}
	// A later write of something else keeps them.
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.Error = "e" }); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Ticket(tk.ID)
	if got.AutoMergeRefusal != "refusé" || got.PRReady != "verte" || !reflect.DeepEqual(got.Threads.List(), threads) {
		t.Fatalf("%+v", got)
	}
	got, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.AutoMergeRefusal, x.PRReady, x.Threads = "", "", NewReviewThreads(nil) })
	if err != nil {
		t.Fatal(err)
	}
	if read, _ := s.Ticket(tk.ID); read.AutoMergeRefusal != "" || read.PRReady != "" || read.Threads != "" || got.Threads != "" {
		t.Fatalf("%+v", read)
	}
}

func TestEventsByTicket(t *testing.T) {
	s, tk := seededTicket(t)
	other, _ := s.CreateTicket(tk.ProjectID, "bug", "u", "d")
	at := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	for _, e := range []Event{
		{At: at.Add(time.Hour), Kind: EventRetourDiscussion, TicketID: tk.ID, Message: "second"},
		{At: at, Kind: EventRelanceCI, TicketID: tk.ID, Message: "premier"},
		{At: at, Kind: EventEchec, TicketID: other.ID, Message: "autre ticket"},
		{At: at, Kind: EventEchec, Message: "aucun ticket"},
	} {
		if err := s.AddEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.EventsByTicket(tk.ID)
	if err != nil || len(got) != 2 || got[0].Message != "premier" || got[1].Message != "second" || !got[0].At.Equal(at) {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestReviewSummaryMarkSurvivesTheDatabase(t *testing.T) {
	s, tk := seededTicket(t)
	threads := []ReviewThread{{ID: "R1", LastID: "R1", Where: "synthèse", Review: true,
		Messages: []ReviewMessage{{Author: "claude", Text: "à revoir"}}}}
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.Threads = NewReviewThreads(threads) }); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Ticket(tk.ID); err != nil || !reflect.DeepEqual(got.Threads.List(), threads) {
		t.Fatalf("%v %+v", err, got.Threads)
	}
}

func TestGeneralCommentMarkSurvivesTheDatabase(t *testing.T) {
	s, tk := seededTicket(t)
	threads := []ReviewThread{{ID: "IC1", LastID: "IC1", Where: "commentaire", Comment: true,
		Messages: []ReviewMessage{{Author: "claude", Text: "à revoir"}}}}
	if _, err := s.UpdateTicket(tk.ID, func(x *Ticket) { x.Threads = NewReviewThreads(threads) }); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Ticket(tk.ID); err != nil || !reflect.DeepEqual(got.Threads.List(), threads) {
		t.Fatalf("%v %+v", err, got.Threads)
	}
}
