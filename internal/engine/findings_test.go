package engine_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"newton/internal/runner"
	"newton/internal/store"
)

// withFindings is a successful result which reports the given defects.
func withFindings(t *testing.T, extra string, titlesAndDescriptions ...string) runner.Result {
	t.Helper()
	var list []map[string]string
	for i := 0; i+1 < len(titlesAndDescriptions); i += 2 {
		list = append(list, map[string]string{"title": titlesAndDescriptions[i], "description": titlesAndDescriptions[i+1]})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	return out(extra + `,"findings":` + string(raw))
}

// developed runs one autonomous ticket up to the pull request with the given Développeur result.
func developed(t *testing.T, results ...runner.Result) (*bench, store.Ticket) {
	t.Helper()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.ff.set(open("pending"))
	b.f.set("developpeur", results...)
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	return b, tk
}

func findingsOf(t *testing.T, b *bench, ticketID int64) []store.Finding {
	t.Helper()
	found, err := b.s.Findings(ticketID)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestDeveloperFindingsAreRecorded(t *testing.T) {
	t.Parallel()
	b, tk := developed(t, withFindings(t, "", "Un", "premier défaut", "Deux", "second\ndéfaut"))
	found := findingsOf(t, b, tk.ID)
	if len(found) != 2 {
		t.Fatalf("%+v", found)
	}
	for i, want := range [][2]string{{"Un", "premier défaut"}, {"Deux", "second\ndéfaut"}} {
		f := found[i]
		if f.Title != want[0] || f.Description != want[1] || f.Part != "developpement" || f.Pass != 1 {
			t.Errorf("%+v", f)
		}
	}
}

func TestResultWithoutFindingsIsAccepted(t *testing.T) {
	t.Parallel()
	b, tk := developed(t, out(""))
	if found := findingsOf(t, b, tk.ID); len(found) != 0 {
		t.Fatal(found)
	}
	if got, _ := b.s.Sections(tk.ID); got["developpement"] != "PARTIE" {
		t.Fatal(got)
	}
}

func TestFindingsFollowThePass(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.ff.set(open("pending"))
	b.f.set("developpeur", withFindings(t, "", "Un", "d"), withFindings(t, "", "Deux", "d"))
	b.f.set("relecteur", out(`,"verdict":"retour"`), withFindings(t, `,"verdict":"ok"`, "Trois", "d"))
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	var got []string
	for _, f := range findingsOf(t, b, tk.ID) {
		got = append(got, f.Title+" "+f.Part+" "+string(rune('0'+f.Pass)))
	}
	if want := "Un developpement 1,Deux developpement 2,Trois revue 2"; strings.Join(got, ",") != want {
		t.Fatal(got)
	}
}

func TestRefusedResultRecordsNoFinding(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.s.SetProjectAutonomous(1, true)
	b.f.set("relecteur", withFindings(t, "", "Un", "d")) // no verdict: the result is refused
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	if len(b.f.callsOf("relecteur")) == 0 {
		t.Fatal("le Relecteur n'a pas tourné")
	}
	if found := findingsOf(t, b, tk.ID); len(found) != 0 {
		t.Fatal(found)
	}
}

func TestQuestionRecordsNoFinding(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", runner.Result{SessionID: "s", Structured: json.RawMessage(
		`{"status":"question","question":"Laquelle ?","findings":[{"title":"Un","description":"d"}]}`)})
	tk := b.ticket(t, "feature", "Filtre")
	b.drain()
	if found := findingsOf(t, b, tk.ID); len(found) != 0 {
		t.Fatal(found)
	}
}

func TestMalformedFindingsDoNotFailTheRun(t *testing.T) {
	t.Parallel()
	b, tk := developed(t, withFindings(t, "",
		strings.Repeat("é", store.MaxTitle+10), strings.Repeat("à", store.MaxDescription+10),
		" ", "sans titre",
		"Sans description", "\n",
		"  Sur\ndeux lignes ", "  d\r\ne  "))
	found := findingsOf(t, b, tk.ID)
	if len(found) != 2 {
		t.Fatalf("%d défauts", len(found))
	}
	if utf8.RuneCountInString(found[0].Title) != store.MaxTitle || utf8.RuneCountInString(found[0].Description) != store.MaxDescription {
		t.Error("bornes non appliquées")
	}
	if found[1].Title != "Sur deux lignes" || found[1].Description != "d\ne" {
		t.Errorf("%q %q", found[1].Title, found[1].Description)
	}
	if got, _ := b.s.Sections(tk.ID); got["developpement"] != "PARTIE" || len(b.f.callsOf("developpeur")) != 1 {
		t.Error("exécution refusée ou relancée", got)
	}
}
