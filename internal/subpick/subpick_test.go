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

func TestScarce(t *testing.T) {
	future := now.Add(time.Hour).Unix()
	past := now.Add(-time.Hour).Unix()
	u := func(five, seven float64) func(*store.Subscription) {
		return func(s *store.Subscription) { s.FiveHourUtil, s.SevenDayUtil = five, seven }
	}
	cases := []struct {
		name        string
		sub         store.Subscription
		five, seven bool
	}{
		{"5 h seule à 0,80", sub(1, u(0.80, 0.1)), true, false},
		{"7 j seule à 0,80", sub(1, u(0.1, 0.80)), false, true},
		{"les deux", sub(1, u(0.9, 0.85)), true, true},
		{"79 % sur les deux", sub(1, u(0.79, 0.79)), false, false},
		{"fenêtre réinitialisée", sub(1, func(s *store.Subscription) { s.FiveHourUtil, s.FiveHourResetsAt = 0.9, past }), false, false},
		{"réinitialisation à venir", sub(1, func(s *store.Subscription) { s.FiveHourUtil, s.FiveHourResetsAt = 0.9, future }), true, false},
		{"épuisé", sub(1, func(s *store.Subscription) { s.FiveHourUtil, s.ExhaustedUntil = 0.95, future }), false, false},
		{"expiré", sub(1, func(s *store.Subscription) { s.FiveHourUtil, s.ExpiresOn = 0.95, "2020-01-01" }), false, false},
	}
	for _, c := range cases {
		got := Scarce(c.sub, now)
		if got.FiveHour != c.five || got.SevenDay != c.seven || got.Any() != (c.five || c.seven) {
			t.Errorf("%s : %+v", c.name, got)
		}
	}
	if got := Scarce(sub(1, u(0.85, 0.1)), now); got.FiveRate != 0.85 {
		t.Errorf("taux : %+v", got)
	}
}

func TestResetWindows(t *testing.T) {
	past := now.Add(-time.Hour).Unix()
	s := sub(1, func(s *store.Subscription) {
		s.FiveHourUtil, s.FiveHourResetsAt, s.SevenDayUtil, s.SevenDayResetsAt = 0.9, past, 0.9, 0
	})
	if five, seven := Elapsed(s, now); !five || seven {
		t.Fatal(five, seven)
	}
}

var hot = func(s *store.Subscription) { s.FiveHourUtil = 0.85 }

func ticketOf(id, project int64) store.Ticket {
	return store.Ticket{ID: id, ProjectID: project, State: "idle", Step: "developpement"}
}

func TestBlockedByStrongerProject(t *testing.T) {
	s1 := sub(1, hot)
	subs := []store.Subscription{s1}
	w := map[int64]map[int64]int{1: {1: 5}, 2: {1: 2}}
	claims := Demand([]store.Ticket{ticketOf(1, 1), ticketOf(2, 2)}, nil, nil, subs, w, now)
	if !Blocked(s1, 2, claims, now) || Blocked(s1, 5, claims, now) {
		t.Fatalf("%+v", claims)
	}
	if claims[1].Project != 1 {
		t.Fatal(claims)
	}
	// sous le seuil, rien n'est bloqué
	cool := sub(1, func(s *store.Subscription) { s.FiveHourUtil = 0.79 })
	if Blocked(cool, 2, claims, now) {
		t.Fatal("bloqué sous le seuil")
	}
	// sans demande d'un projet plus fort
	if c := Demand([]store.Ticket{ticketOf(2, 2)}, nil, nil, subs, w, now); Blocked(s1, 2, c, now) {
		t.Fatal("bloqué sans projet plus fort")
	}
}

func TestBlockedFallsBackToOtherSubscription(t *testing.T) {
	subs := []store.Subscription{sub(1, hot), sub(2, nil)}
	w := map[int64]map[int64]int{1: {1: 5}, 2: {1: 2, 2: 1}}
	claims := Demand([]store.Ticket{ticketOf(1, 1), ticketOf(2, 2)}, nil, nil, subs, w, now)
	if s, ok := ChooseOpen(subs, w[2], claims, now); !ok || s.ID != 2 {
		t.Fatal(s, ok)
	}
	// B sans autre abonnement : rien
	w2 := map[int64]map[int64]int{1: {1: 5}, 2: {1: 2}}
	if _, ok := ChooseOpen(subs, w2[2], claims, now); ok {
		t.Fatal("aurait dû attendre")
	}
}

// Option 2 : le projet plus fort qui part ailleurs ne bloque pas.
func TestStrongerProjectLeavingElsewhereDoesNotBlock(t *testing.T) {
	subs := []store.Subscription{sub(1, hot), sub(2, func(s *store.Subscription) { s.FiveHourUtil = 0.1 })}
	w := map[int64]map[int64]int{1: {1: 5, 2: 5}, 2: {1: 2}}
	claims := Demand([]store.Ticket{ticketOf(1, 1), ticketOf(2, 2)}, nil, nil, subs, w, now)
	if c, ok := claims[2]; !ok || c.Project != 1 {
		t.Fatalf("%+v", claims)
	}
	if s, ok := ChooseOpen(subs, w[2], claims, now); !ok || s.ID != 1 {
		t.Fatal(s, ok)
	}
}

func TestEqualWeightsDoNotBlock(t *testing.T) {
	s1 := sub(1, hot)
	w := map[int64]map[int64]int{1: {1: 3}, 2: {1: 3}}
	claims := Demand([]store.Ticket{ticketOf(1, 1), ticketOf(2, 2)}, nil, nil, []store.Subscription{s1}, w, now)
	if Blocked(s1, 3, claims, now) {
		t.Fatal("poids égaux")
	}
}

func TestDemandCountsScoutAndResume(t *testing.T) {
	s1 := sub(1, hot)
	subs := []store.Subscription{s1, sub(2, nil)}
	w := map[int64]map[int64]int{1: {1: 5, 2: 5}, 2: {1: 2}}
	// Éclaireur : le projet 1 prendrait S2 (moins consommé) : pas de demande sur S1
	if c := Demand(nil, nil, []int64{1}, subs, w, now); c[1].Weight != 0 || c[2].Project != 1 {
		t.Fatalf("%+v", c)
	}
	// session coupée sur S1 : demande sur S1 malgré S2
	last := map[int64]store.Run{1: {Status: "quota", Agent: "analyste", SessionID: "s", SubscriptionID: 1}}
	tk := ticketOf(1, 1)
	tk.Agent = "analyste"
	if c := Demand([]store.Ticket{tk}, last, nil, subs, w, now); c[1].Project != 1 || c[1].Weight != 5 {
		t.Fatalf("%+v", c)
	}
	// projet seul sur S1 : l'Éclaireur compte
	w1 := map[int64]map[int64]int{1: {1: 5}}
	if c := Demand(nil, nil, []int64{1}, subs, w1, now); c[1].Weight != 5 {
		t.Fatalf("%+v", c)
	}
}

func TestChooseOpenEqualsChooseBelowThreshold(t *testing.T) {
	subs := []store.Subscription{
		sub(1, func(s *store.Subscription) { s.FiveHourUtil = 0.5 }),
		sub(2, func(s *store.Subscription) { s.FiveHourUtil = 0.2 }),
		sub(3, func(s *store.Subscription) { s.SevenDayUtil = 0.79 }),
	}
	for _, w := range []map[int64]int{{1: 5, 2: 5, 3: 1}, {1: 1, 2: 2, 3: 3}, {1: 0, 2: 0, 3: 1}, {}} {
		claims := Claims{1: {Project: 9, Weight: 5}, 2: {Project: 9, Weight: 5}, 3: {Project: 9, Weight: 5}}
		a, aok := Choose(subs, w, now)
		b, bok := ChooseOpen(subs, w, claims, now)
		if a.ID != b.ID || aok != bok {
			t.Fatal(w, a, b)
		}
	}
}
