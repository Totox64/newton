package engine_test

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"newton/internal/runner"
)

func headOf(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Error(err)
	}
	return strings.TrimSpace(string(out))
}

func TestReviewRecordsTheReviewedCommit(t *testing.T) {
	// Not parallel: gitIdentity changes the environment of the process.
	gitIdentity(t)
	b := newBench(t)
	b.happy()
	n := 0
	b.f.do("developpeur", func(dir string) { n++; commitFile(t, dir, "code.txt", strings.Repeat("x\n", n)) })
	// A question, then a refused review (no verdict), then "retour", then "ok".
	question := runner.Result{SessionID: "s", Structured: json.RawMessage(`{"status":"question","question":"Quoi ?"}`)}
	b.f.set("relecteur", question, out(""), out(`,"verdict":"retour"`), out(`,"verdict":"ok"`))
	tk := b.ticket(t, "feature", "Filtre")
	var heads, recorded []string
	b.f.do("relecteur", func(dir string) {
		got, _ := b.s.Ticket(tk.ID)
		heads, recorded = append(heads, headOf(t, dir)), append(recorded, got.ReviewedSHA)
	})
	b.s.SetProjectAutonomous(1, true)
	b.ff.set(open("pending"))
	b.drain()
	if err := b.e.Answer(tk.ID, "ceci"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if len(heads) != 4 {
		t.Fatal("revues :", len(heads))
	}
	// Seen at the start of each run: nothing after the question nor the refused review, then the "retour" one.
	if recorded[1] != "" || recorded[2] != "" || recorded[3] != heads[2] {
		t.Fatal(recorded, heads)
	}
	if got, _ := b.s.Ticket(tk.ID); got.ReviewedSHA != heads[3] || heads[3] == heads[2] {
		t.Fatal(got.ReviewedSHA, heads)
	}
}
