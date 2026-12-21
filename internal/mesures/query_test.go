package mesures

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func TestParseDefaults(t *testing.T) {
	q, err := Parse([]string{"tokens"}, now)
	if err != nil || q.View != ViewTokens || q.By != ByAgent || q.Limit != 50 || !q.To.Equal(now) || !q.From.Equal(now.Add(-7*24*time.Hour)) || q.ProjectID != 0 || q.Current || q.JSON {
		t.Fatalf("%+v %v", q, err)
	}
}

func TestParsePeriods(t *testing.T) {
	for _, c := range []struct {
		args     []string
		from, to time.Time
	}{
		{[]string{"journal", "--depuis", "2026-12-01"}, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), now},
		{[]string{"journal", "--depuis=2026-12-01T10:00:00+01:00", "--jusqu-a", "2026-12-05"}, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)},
		{[]string{"journal", "--depuis", "24h"}, now.Add(-24 * time.Hour), now},
		{[]string{"journal", "--depuis", "7j", "--jusqu-a", "1j"}, now.Add(-7 * 24 * time.Hour), now.Add(-24 * time.Hour)},
		{[]string{"journal", "--jusqu-a", "2026-12-10"}, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)},
	} {
		q, err := Parse(c.args, now)
		if err != nil || !q.From.Equal(c.from) || !q.To.Equal(c.to) {
			t.Errorf("%v : %v %v %v", c.args, q.From, q.To, err)
		}
	}
}

func TestParseOptions(t *testing.T) {
	q, err := Parse([]string{"tokens", "--par", "modele", "--projet", "courant", "--agent", "eclaireur", "--limite", "5", "--json"}, now)
	if err != nil || q.By != ByModele || !q.Current || q.Agent != "eclaireur" || q.Limit != 5 || !q.JSON {
		t.Fatalf("%+v %v", q, err)
	}
	if q, err = Parse([]string{"usage", "--projet=12"}, now); err != nil || q.ProjectID != 12 || q.Current {
		t.Fatalf("%+v %v", q, err)
	}
	if q, err = Parse([]string{"--aide"}, now); err != nil || !q.Help {
		t.Fatalf("%+v %v", q, err)
	}
	if q, err = Parse([]string{"journal", "--aide"}, now); err != nil || !q.Help {
		t.Fatalf("%+v %v", q, err)
	}
}

func TestParseErrors(t *testing.T) {
	for args, want := range map[string]string{
		"":                            "vue",
		"inconnue":                    "vue",
		"journal --depuis hier":       "date illisible",
		"journal --depuis 2026-13-40": "date illisible",
		"journal --agent robot":       "agent inconnu",
		"tokens --par jour":           "--par attend",
		"journal --par agent":         "--par",
		"journal --limite 0":          "--limite",
		"journal --limite x":          "--limite",
		"usage --agent analyste":      "--agent",
		"journal --projet abc":        "--projet",
		"journal --projet 0":          "--projet",
		"journal --depuis":            "attend une valeur",
		"journal --db x":              "option inconnue",
		"journal tokens":              "inattendu",
		"journal --depuis 2026-12-30": "période est vide",
		"journal --json=1":            "ne prend pas de valeur",
	} {
		_, err := Parse(strings.Fields(args), now)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q : %v (attendu %q)", args, err, want)
		}
	}
	if _, err := Parse(nil, now); !errors.Is(err, ErrView) {
		t.Fatal(err)
	}
}

func TestParseAuditeur(t *testing.T) {
	q, err := Parse([]string{"executions", "--agent", "auditeur"}, now)
	if err != nil || q.Agent != "auditeur" {
		t.Fatalf("%+v %v", q, err)
	}
	if _, err := Parse([]string{"executions", "--agent", "robot"}, now); err == nil || !strings.Contains(err.Error(), "auditeur") {
		t.Fatal(err)
	}
}
