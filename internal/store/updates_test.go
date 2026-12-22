package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func updateBench(t *testing.T, newton bool) *Store {
	t.Helper()
	s := openStore(t, filepath.Join(t.TempDir(), "newton.db"))
	p, _ := s.CreateProject("newton", "u", "main")
	if newton {
		if err := s.SetNewton(p.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	s.CreateSubscription("perso", "tok-secret-123")
	return s
}

func failure(attempt, commit, errText string) Update {
	return Update{Attempt: attempt, Commit: commit, From: "1111111aaaa", Stage: StageControle, Error: errText,
		RolledBack: true, At: time.Date(2026, 12, 22, 14, 5, 0, 0, time.UTC)}
}

func kinds(t *testing.T, s *Store) (out []string) {
	t.Helper()
	evs, err := s.Events()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

func TestRecordUpdateIsIdempotent(t *testing.T) {
	s := updateBench(t, true)
	u := failure("a1", "2222222bbbb", "41 tickets attendus, 0 retrouvés")
	for range 2 {
		if err := s.RecordUpdate(u); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(kinds(t, s), " "); got != "maj_debut maj_echec retour_arriere" {
		t.Fatal(got)
	}
	tickets, _ := s.TicketsByProject(1)
	if len(tickets) != 1 || tickets[0].Kind != "bug" || tickets[0].Step != "backlog" {
		t.Fatalf("%+v", tickets)
	}
	for _, want := range []string{"2222222bbbb", "contrôle de bon fonctionnement", "41 tickets attendus, 0 retrouvés", "1111111"} {
		if !strings.Contains(tickets[0].Description, want) {
			t.Errorf("%q absent de %q", want, tickets[0].Description)
		}
	}
	if tickets[0].Title != "Mise à jour vers 2222222 : échec au contrôle" {
		t.Error(tickets[0].Title)
	}
	last, ok, err := s.LastUpdate()
	if err != nil || !ok || last.Commit != "2222222bbbb" || last.OK || !last.RolledBack || last.TicketID != tickets[0].ID || !last.At.Equal(u.At) {
		t.Fatalf("%+v %v %v", last, ok, err)
	}
}

func TestOneBugTicketPerFailedCommit(t *testing.T) {
	s := updateBench(t, true)
	for _, a := range []string{"a1", "a2"} {
		if err := s.RecordUpdate(failure(a, "2222222bbbb", "boum")); err != nil {
			t.Fatal(err)
		}
	}
	tickets, _ := s.TicketsByProject(1)
	last, _, _ := s.LastUpdate()
	if len(tickets) != 1 || last.Attempt != "a2" || last.TicketID != tickets[0].ID {
		t.Fatalf("%+v %+v", tickets, last)
	}
	if failed, err := s.FailedUpdate("2222222bbbb"); err != nil || !failed {
		t.Fatal(failed, err)
	}
	if failed, _ := s.FailedUpdate("3333333"); failed {
		t.Fatal("un autre commit n'a pas échoué")
	}
}

func TestUpdateWithoutNewtonProject(t *testing.T) {
	s := updateBench(t, false)
	if err := s.RecordUpdate(failure("a1", "2222222", "boum")); err != nil {
		t.Fatal(err)
	}
	tickets, _ := s.TicketsByProject(1)
	last, ok, _ := s.LastUpdate()
	failed, _ := s.FailedUpdate("2222222")
	if len(tickets) != 0 || !ok || last.TicketID != 0 || !failed || len(kinds(t, s)) != 3 {
		t.Fatal(tickets, last, failed)
	}
}

func TestUpdateErrorIsMaskedAndBounded(t *testing.T) {
	s := updateBench(t, true)
	if err := s.RecordUpdate(failure("a1", "2222222", strings.Repeat("é", 30_000)+"\n``` token tok-secret-123 fin")); err != nil {
		t.Fatal(err)
	}
	tickets, _ := s.TicketsByProject(1)
	last, _, _ := s.LastUpdate()
	texts := []string{tickets[0].Description, last.Error}
	evs, _ := s.Events()
	for _, e := range evs {
		texts = append(texts, e.Message)
	}
	for _, text := range texts {
		if strings.Contains(text, "tok-secret") {
			t.Fatal("token non masqué")
		}
	}
	if !strings.Contains(last.Error, "[token masqué] fin") || utf8.RuneCountInString(tickets[0].Description) > MaxTitle*30 || !utf8.ValidString(last.Error) {
		t.Fatal(len(last.Error))
	}
}

func TestSuccessfulUpdate(t *testing.T) {
	s := updateBench(t, true)
	if err := s.RecordUpdate(Update{Attempt: "a1", Commit: "2222222", From: "1111111", OK: true, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	tickets, _ := s.TicketsByProject(1)
	if got := strings.Join(kinds(t, s), " "); got != "maj_debut maj_reussie" || len(tickets) != 0 {
		t.Fatal(got, tickets)
	}
	if failed, _ := s.FailedUpdate("2222222"); failed {
		t.Fatal("une réussite n'est pas un échec")
	}
}

func TestAutoUpdateSwitch(t *testing.T) {
	s := updateBench(t, false)
	for _, want := range []bool{true, false, true} {
		if err := s.SetAutoUpdate(want); err != nil {
			t.Fatal(err)
		}
		if got, err := s.AutoUpdate(); err != nil || got != want {
			t.Fatal(got, want, err)
		}
	}
}
