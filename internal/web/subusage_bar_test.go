package web_test

import (
	"testing"
	"time"

	"newton/internal/store"
)

// A reset time that goes by writes nothing to the database: the open pages must still follow.
func TestVersionChangesWhenAWindowResets(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	sub, err := s.CreateSubscription("perso", "tok")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Unix() + 2
	if err := s.UpdateQuota(sub.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.42, FiveHourResetsAt: at}); err != nil {
		t.Fatal(err)
	}
	before := versionOf(t, h)
	time.Sleep(time.Until(time.Unix(at, 0)) + 50*time.Millisecond)
	if after := versionOf(t, h); after == before {
		t.Fatal("version inchangée après la réinitialisation :", after)
	}
}

// A reading adds one write and removes one reset window: the two must not cancel out.
func TestVersionChangesWhenAReadingFollowsAReset(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	sub, err := s.CreateSubscription("perso", "tok")
	if err != nil {
		t.Fatal(err)
	}
	read := func(at time.Time) {
		t.Helper()
		if err := s.UpdateQuota(sub.ID, store.QuotaUpdate{Status: "allowed", FiveHourUtil: 0.42, FiveHourResetsAt: at.Unix()}); err != nil {
			t.Fatal(err)
		}
	}
	read(time.Now().Add(-time.Hour))
	before := versionOf(t, h)
	read(time.Now().Add(time.Hour))
	if after := versionOf(t, h); after == before {
		t.Fatal("version inchangée après un nouveau relevé :", after)
	}
}
