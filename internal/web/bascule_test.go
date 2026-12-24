package web_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"newton/internal/store"
)

func journalPage(h http.Handler, tk store.Ticket) string {
	return plain(do(h, "GET", "/tickets/"+strconv.FormatInt(tk.ID, 10)+"/journal", nil).Body.String())
}

func cutRun(t *testing.T, s *store.Store, tk store.Ticket, sub int64, status, msg string, in, out int64) {
	t.Helper()
	run, err := s.StartRun(tk.ID, sub, "analyste", "opus")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(run.ID, status, store.RunOutcome{SessionID: "s1", Error: msg, InputTokens: in, OutputTokens: out}); err != nil {
		t.Fatal(err)
	}
}

// Critères 9 et 10 : colonne « Abonnement », une ligne par morceau, total = somme des lignes.
func TestJournalShowsSubscriptionOfEachRun(t *testing.T) {
	t.Parallel()
	h, s, p, _ := twoSubs(t)
	tk := waiting(t, s, p.ID, "coupé", "specification", "idle", "analyste")
	cutRun(t, s, tk, 1, "quota", "limite", 100, 10)
	cutRun(t, s, tk, 2, "done", "", 200, 20)
	page := journalPage(h, tk)
	for _, want := range []string{"Abonnement", "perso", "pro", "quota atteint", "reprise de la session", "300 / 30"} {
		if !strings.Contains(page, want) {
			t.Errorf("%q absent : %s", want, page)
		}
	}
}

// Critère 6 et 7 : la reprise refusée reste dans l'historique avec son message, suivie d'une session neuve.
func TestJournalShowsRefusedResume(t *testing.T) {
	t.Parallel()
	h, s, p, _ := twoSubs(t)
	tk := waiting(t, s, p.ID, "coupé", "specification", "idle", "analyste")
	cutRun(t, s, tk, 1, "quota", "limite", 0, 0)
	cutRun(t, s, tk, 2, "refused", "No conversation found with session ID: s1", 0, 0)
	cutRun(t, s, tk, 2, "done", "", 0, 0)
	page := journalPage(h, tk)
	for _, want := range []string{"reprise refusée", "No conversation found", "session neuve", "reprise de la session"} {
		if !strings.Contains(page, want) {
			t.Errorf("%q absent : %s", want, page)
		}
	}
}
