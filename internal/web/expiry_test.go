package web

import (
	"strings"
	"testing"
	"time"

	"newton/internal/store"
)

// Le 21/12/2026 à midi, heure locale.
var today = time.Date(2026, 12, 21, 12, 0, 0, 0, time.Local)

func TestExpiryOf(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		on    string
		state string
		days  int
	}{
		{"2027-01-05", "", 15}, // J+15 : rien
		{"2027-01-04", "soon", 14},
		{"2026-12-21", "soon", 0},
		{"2026-12-20", "expired", -1},
		{"", "", 0},
	} {
		state, days := expiryOf(c.on, today)
		if state != c.state || (c.state != "" && days != c.days) {
			t.Errorf("%q : %q %d, attendu %q %d", c.on, state, days, c.state, c.days)
		}
	}
	// Tard le soir, le jour de l'échéance, ce n'est pas encore expiré.
	late := time.Date(2026, 12, 21, 23, 59, 0, 0, time.Local)
	if state, _ := expiryOf("2026-12-21", late); state != "soon" {
		t.Fatal(state)
	}
	// Le changement d'heure ne fausse pas le compte (28/03/2027 : passage à l'heure d'été en Europe).
	if state, days := expiryOf("2027-03-29", time.Date(2027, 3, 15, 0, 30, 0, 0, time.Local)); state != "soon" || days != 14 {
		t.Fatal(state, days)
	}
}

func TestParseExpiry(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "  ", "abc", "2026-12-20", "2026-13-40"} {
		if _, err := parseExpiry(bad, today); err == nil || err.Error() == "" {
			t.Errorf("%q accepté", bad)
		}
	}
	if got, err := parseExpiry("2026-12-21", today); err != nil || got != "2026-12-21" {
		t.Fatal(got, err)
	}
	if got, err := parseExpiry(" 2027-06-01 ", today); err != nil || got != "2027-06-01" {
		t.Fatal(got, err)
	}
	if _, err := parseExpiry("2026-12-20", today); !strings.Contains(err.Error(), "20/12/2026") {
		t.Fatal(err)
	}
}

func TestDefaultExpiryAndDay(t *testing.T) {
	t.Parallel()
	if got := defaultExpiry(today); got != "2027-12-21" {
		t.Fatal(got)
	}
	if got := day("2027-01-03"); got != "03/01/2027" {
		t.Fatal(got)
	}
	if got := day(""); got != "" {
		t.Fatal(got)
	}
}

func TestExpiryAlerts(t *testing.T) {
	t.Parallel()
	subs := []store.Subscription{
		{Name: "a", ExpiresOn: "2027-06-01"},
		{Name: "b", ExpiresOn: "2026-12-26"},
		{Name: "c", ExpiresOn: ""},
	}
	al := expiryAlerts(subs, today)
	if len(al) != 1 || al[0].Name != "b" || al[0].State != "soon" || al[0].Days != 5 || al[0].On != "2026-12-26" {
		t.Fatalf("%+v", al)
	}
}

func TestChangesFollowsTheDay(t *testing.T) {
	t.Parallel()
	s := &server{}
	a := s.dayNumber(today)
	b := s.dayNumber(today.AddDate(0, 0, 1))
	if b != a+1 {
		t.Fatal(a, b)
	}
	if s.dayNumber(today.Add(time.Hour)) != a {
		t.Fatal("même jour, numéro différent")
	}
}

func TestSubscriptionViewExpiry(t *testing.T) {
	t.Parallel()
	ok := store.Subscription{Name: "premier", ExpiresOn: "2027-12-21"}
	soon := store.Subscription{Name: "second", ExpiresOn: "2026-12-24"}
	gone := store.Subscription{Name: "ancien", ExpiresOn: "2026-12-10"}
	if v := subscriptionView([]store.Subscription{ok, soon}, today); v.Class != "expiry" || !strings.Contains(v.Label, "second") || !strings.Contains(v.Label, "expire bientôt") {
		t.Fatalf("%+v", v)
	}
	if v := subscriptionView([]store.Subscription{ok, gone}, today); v.Class != "expired" || !strings.Contains(v.Label, "ancien") || !strings.Contains(v.Label, "expiré") {
		t.Fatalf("%+v", v)
	}
	// L'expiré passe avant l'expire bientôt.
	if v := subscriptionView([]store.Subscription{soon, gone}, today); v.Class != "expired" {
		t.Fatalf("%+v", v)
	}
	// Le quota atteint reste prioritaire : c'est lui qui arrête les agents.
	q := ok
	q.ExhaustedUntil = today.Add(time.Hour).Unix()
	if v := subscriptionView([]store.Subscription{q, gone}, today); v.Class != "quota" {
		t.Fatalf("%+v", v)
	}
	// Sans expiration en vue, le comportement d'avant.
	if v := subscriptionView([]store.Subscription{ok}, today); v.Class != "ok" || v.Label != "premier" {
		t.Fatalf("%+v", v)
	}
	w := ok
	w.QuotaStatus = "allowed_warning"
	if v := subscriptionView([]store.Subscription{w}, today); v.Class != "warn" {
		t.Fatalf("%+v", v)
	}
}
