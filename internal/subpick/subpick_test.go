package subpick

import (
	"testing"
	"time"

	"newton/internal/store"
)

var now = time.Date(2026, 12, 21, 12, 0, 0, 0, time.Local)

func sub(id int64, mod func(*store.Subscription)) store.Subscription {
	s := store.Subscription{ID: id, ExpiresOn: "2027-12-21"}
	if mod != nil {
		mod(&s)
	}
	return s
}

func chosen(t *testing.T, subs []store.Subscription, w map[int64]int) int64 {
	t.Helper()
	s, ok := Choose(subs, w, now)
	if !ok {
		return 0
	}
	return s.ID
}

func TestChoose(t *testing.T) {
	plain := func(id int64) store.Subscription { return sub(id, nil) }
	u := func(five, seven float64) func(*store.Subscription) {
		return func(s *store.Subscription) { s.FiveHourUtil, s.SevenDayUtil = five, seven }
	}
	future := now.Add(time.Hour).Unix()
	past := now.Add(-time.Hour).Unix()
	cases := []struct {
		name string
		subs []store.Subscription
		w    map[int64]int
		want int64
	}{
		{"poids le plus gros", []store.Subscription{plain(1), plain(2)}, map[int64]int{1: 3, 2: 5}, 2},
		{"5 h le plus bas", []store.Subscription{sub(1, u(0.4, 0)), sub(2, u(0.1, 0.9))}, map[int64]int{1: 3, 2: 3}, 2},
		{"7 j si 5 h égaux", []store.Subscription{sub(1, u(0.2, 0.6)), sub(2, u(0.2, 0.3))}, map[int64]int{1: 3, 2: 3}, 2},
		{"plus ancien si égalité", []store.Subscription{plain(2), plain(1)}, map[int64]int{1: 3, 2: 3}, 1},
		{"fenêtre 5 h réinitialisée = 0", []store.Subscription{
			sub(1, func(s *store.Subscription) { s.FiveHourUtil, s.FiveHourResetsAt = 0.9, past }),
			sub(2, u(0.1, 0))}, map[int64]int{1: 3, 2: 3}, 1},
		{"fenêtre 5 h future compte", []store.Subscription{
			sub(1, func(s *store.Subscription) { s.FiveHourUtil, s.FiveHourResetsAt = 0.9, future }),
			sub(2, u(0.1, 0))}, map[int64]int{1: 3, 2: 3}, 2},
		{"fenêtre 7 j réinitialisée = 0", []store.Subscription{
			sub(1, func(s *store.Subscription) { s.SevenDayUtil, s.SevenDayResetsAt = 0.9, past }),
			sub(2, u(0, 0.1))}, map[int64]int{1: 3, 2: 3}, 1},
		{"poids 0 seul : jamais", []store.Subscription{plain(1)}, map[int64]int{1: 0}, 0},
		{"poids 0 écarté", []store.Subscription{plain(1), plain(2)}, map[int64]int{1: 0, 2: 1}, 2},
		{"expiré écarté", []store.Subscription{sub(1, func(s *store.Subscription) { s.ExpiresOn = "2026-12-20" }), plain(2)}, map[int64]int{1: 5, 2: 1}, 2},
		{"expire aujourd'hui : utilisable", []store.Subscription{sub(1, func(s *store.Subscription) { s.ExpiresOn = "2026-12-21" })}, map[int64]int{1: 3}, 1},
		{"sans date : utilisable", []store.Subscription{sub(1, func(s *store.Subscription) { s.ExpiresOn = "" })}, map[int64]int{1: 3}, 1},
		{"épuisé écarté", []store.Subscription{sub(1, func(s *store.Subscription) { s.ExhaustedUntil = future }), plain(2)}, map[int64]int{1: 5, 2: 1}, 2},
		{"épuisement passé : utilisable", []store.Subscription{sub(1, func(s *store.Subscription) { s.ExhaustedUntil = past })}, map[int64]int{1: 3}, 1},
		{"liste vide", nil, nil, 0},
	}
	for _, c := range cases {
		if got := chosen(t, c.subs, c.w); got != c.want {
			t.Errorf("%s : %d au lieu de %d", c.name, got, c.want)
		}
	}
}

func TestBlock(t *testing.T) {
	soon, later := now.Add(time.Hour).Unix(), now.Add(3*time.Hour).Unix()
	exhausted := func(id int64, until int64) store.Subscription {
		return sub(id, func(s *store.Subscription) { s.ExhaustedUntil = until })
	}
	expired := func(id int64) store.Subscription {
		return sub(id, func(s *store.Subscription) { s.ExpiresOn = "2020-01-01" })
	}
	cases := []struct {
		name   string
		subs   []store.Subscription
		w      map[int64]int
		reason string
		until  int64
	}{
		{"aucun abonnement", nil, nil, "none", 0},
		{"utilisable", []store.Subscription{sub(1, nil)}, map[int64]int{1: 3}, "", 0},
		{"tous à 0", []store.Subscription{sub(1, nil), sub(2, nil)}, map[int64]int{1: 0, 2: 0}, "weights", 0},
		{"autorisés expirés", []store.Subscription{expired(1), sub(2, nil)}, map[int64]int{1: 3, 2: 0}, "expired", 0},
		{"autorisés épuisés", []store.Subscription{exhausted(1, later), exhausted(2, soon), exhausted(3, 1)}, map[int64]int{1: 3, 2: 3, 3: 0}, "quota", soon},
		{"un épuisé, un utilisable", []store.Subscription{exhausted(1, later), sub(2, nil)}, map[int64]int{1: 3, 2: 3}, "", 0},
		{"épuisé et expiré : quota sur l'épuisé non expiré", []store.Subscription{exhausted(1, later), expired(2)}, map[int64]int{1: 3, 2: 3}, "quota", later},
	}
	for _, c := range cases {
		r, u := Block(c.subs, c.w, now)
		if r != c.reason || u != c.until {
			t.Errorf("%s : %q %d au lieu de %q %d", c.name, r, u, c.reason, c.until)
		}
	}
}

func TestResumeOn(t *testing.T) {
	later := now.Add(time.Hour).Unix()
	cut := store.Run{SubscriptionID: 1, Agent: "testeur", Status: "quota", SessionID: "s"}
	a := sub(1, nil)
	b := sub(2, nil)
	w := map[int64]int{1: 3, 2: 3}
	if s, waits, ok := ResumeOn(cut, "testeur", []store.Subscription{a, b}, w, now); !ok || waits || s.ID != 1 {
		t.Fatal("reprise sur A", s, waits, ok)
	}
	ex := sub(1, func(s *store.Subscription) { s.ExhaustedUntil = later })
	if s, waits, ok := ResumeOn(cut, "testeur", []store.Subscription{ex, b}, w, now); !ok || !waits || s.ID != 1 {
		t.Fatal("attente de A", s, waits, ok)
	}
	if _, _, ok := ResumeOn(cut, "testeur", []store.Subscription{a, b}, map[int64]int{1: 0, 2: 3}, now); ok {
		t.Fatal("poids 0 : plus de reprise")
	}
	old := sub(1, func(s *store.Subscription) { s.ExpiresOn = "2020-01-01" })
	if _, _, ok := ResumeOn(cut, "testeur", []store.Subscription{old, b}, w, now); ok {
		t.Fatal("expiré : plus de reprise")
	}
	if _, _, ok := ResumeOn(cut, "relecteur", []store.Subscription{a, b}, w, now); ok {
		t.Fatal("autre agent")
	}
	other := cut
	other.Status = "done"
	if _, _, ok := ResumeOn(other, "testeur", []store.Subscription{a, b}, w, now); ok {
		t.Fatal("pas coupée")
	}
	other = cut
	other.SessionID = ""
	if _, _, ok := ResumeOn(other, "testeur", []store.Subscription{a, b}, w, now); ok {
		t.Fatal("sans session")
	}
}
