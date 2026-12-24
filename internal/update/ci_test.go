package update

import (
	"testing"
	"time"

	"newton/internal/forge"
)

func checks(sha string, buckets ...string) forge.CommitChecks {
	c := forge.CommitChecks{SHA: sha}
	for _, b := range buckets {
		c.Checks = append(c.Checks, forge.Check{Name: b, Bucket: b, Link: "url/" + sha + "/" + b})
	}
	return c
}

func TestCommitState(t *testing.T) {
	truncated := checks("a", "pass")
	truncated.Truncated = true
	for name, c := range map[string]struct {
		commit forge.CommitChecks
		age    time.Duration
		want   string
	}{
		"liste tronquée":       {truncated, time.Hour, CIUnreadable},
		"pas encore apparue":   {checks("a"), CIAppears - time.Second, CIRunning},
		"aucun après le délai": {checks("a"), CIAppears, CINone},
		"en cours":             {checks("a", "pass", "pending"), 0, CIRunning},
		"en cours avec échec":  {checks("a", "fail", "pending"), 0, CIRunning},
		"échec":                {checks("a", "pass", "fail"), 0, CIRed},
		"annulée":              {checks("a", "pass", "cancel"), 0, CIRed},
		"verte":                {checks("a", "pass", "skipping"), 0, CIGreen},
		"tout sauté":           {checks("a", "skipping"), 0, CINone},
	} {
		if got := commitState(c.commit, c.age); got != c.want {
			t.Errorf("%s : %q, attendu %q", name, got, c.want)
		}
	}
	if CIAppears != 3*time.Minute {
		t.Error(CIAppears)
	}
}

func TestTargetIsTheNewestGreenCommit(t *testing.T) {
	old := func(string) time.Duration { return time.Hour }
	for name, c := range map[string]struct {
		history History // newest first
		age     func(string) time.Duration
		want    string
		running bool
	}{
		"A vert, B en cours":     {History{[]forge.CommitChecks{checks("b", "pending"), checks("a", "pass")}, true}, old, "a", true},
		"A en cours, B fusionné": {History{[]forge.CommitChecks{checks("b", "pending"), checks("a", "pending")}, true}, old, "", true},
		"A vert, B rouge":        {History{[]forge.CommitChecks{checks("b", "fail"), checks("a", "pass")}, true}, old, "a", false},
		"A et B verts":           {History{[]forge.CommitChecks{checks("b", "pass"), checks("a", "pass")}, true}, old, "b", false},
		"A rouge, B vert":        {History{[]forge.CommitChecks{checks("b", "pass"), checks("a", "fail")}, true}, old, "b", false},
		"A en cours, B vert":     {History{[]forge.CommitChecks{checks("b", "pass"), checks("a", "pending")}, true}, old, "b", true},
		"dépôt sans CI":          {History{[]forge.CommitChecks{checks("b"), checks("a")}, false}, old, "b", false},
		"sans CI, trop récent": {History{[]forge.CommitChecks{checks("b")}, false},
			func(string) time.Duration { return CIAppears - 1 }, "", true},
		"avec CI, tête sans contrôle":    {History{[]forge.CommitChecks{checks("b")}, true}, old, "", false},
		"le sans contrôle ne bloque pas": {History{[]forge.CommitChecks{checks("b"), checks("a", "pass")}, true}, old, "a", false},
	} {
		cs := candidates(c.history, c.age)
		if got := newestGreen(cs, c.history.HasCI); got != c.want {
			t.Errorf("%s : cible %q, attendu %q", name, got, c.want)
		}
		if got := anyRunning(cs); got != c.running {
			t.Errorf("%s : en cours %v", name, got)
		}
	}
}

// The link opens the first failed check, else the first check.
func TestCandidateLink(t *testing.T) {
	cs := candidates(History{Commits: []forge.CommitChecks{
		checks("b", "pass", "cancel", "fail"), checks("a", "pass", "pass"), checks("z")}},
		func(string) time.Duration { return 0 })
	if cs[0].Link != "url/b/cancel" || cs[1].Link != "url/a/pass" || cs[2].Link != "" {
		t.Fatal(cs)
	}
}
