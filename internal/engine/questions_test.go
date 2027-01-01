package engine_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/runner"
)

func askQuestions(session, fields string) runner.Result {
	return runner.Result{SessionID: session, Structured: json.RawMessage(`{"status":"question",` + fields + `}`)}
}

const threeQuestions = `"questions":["Un ?","Deux ?","Trois ?"]`

func TestParseOutcomeGathersQuestions(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		fields string
		want   []string
	}{
		{threeQuestions, []string{"Un ?", "Deux ?", "Trois ?"}},
		{`"question":"Un ?"`, []string{"Un ?"}},
		{`"questions":[" Un ? ","","  \n","Deux ?","Un ?"]`, []string{"Un ?", "Deux ?"}},
		{`"questions":["Un ?","Deux ?"],"question":"Deux ?"`, []string{"Un ?", "Deux ?"}},
		{`"questions":["Un ?"],"question":"Deux ?"`, []string{"Un ?", "Deux ?"}},
		{`"questions":[],"question":" "`, nil},
	} {
		o, err := engine.ParseOutcomeForTest(askQuestions("s", c.fields).Structured)
		if err != nil || !slices.Equal(o.Questions, c.want) {
			t.Errorf("%s : %q %v", c.fields, o.Questions, err)
		}
	}
}

func TestSeveralQuestionsStopTicketOnce(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", askQuestions("s1", threeQuestions))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "question" || got.OpenQuestions != 3 {
		t.Fatalf("%+v", got)
	}
	open, err := b.s.OpenQuestions(tk.ID)
	if err != nil || len(open) != 3 || open[0].Text != "Un ?" || open[1].Text != "Deux ?" || open[2].Text != "Trois ?" {
		t.Fatalf("%+v %v", open, err)
	}
	if runs, _ := b.s.RunsByTicket(tk.ID); len(runs) != 1 || runs[0].Status != "question" {
		t.Fatalf("%+v", runs)
	}
}

func TestEmptyQuestionListIsRefused(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	b.f.set("analyste", askQuestions("s1", `"questions":["  "]`))
	tk := b.ticket(t, "feature", "A")
	b.drain()
	got, _ := b.s.Ticket(tk.ID)
	if got.State != "failed" || !strings.Contains(got.Error, "statut question sans question") {
		t.Fatalf("%+v", got)
	}
}

func TestScoutPutsEveryQuestionInSheet(t *testing.T) {
	t.Parallel()
	for fields, want := range map[string]string{
		`"questions":["Quelle clé ?","Quel port ?\nEt quel hôte ?"]`: "## À demander\n\n- Quelle clé ?\n- Quel port ?\n  Et quel hôte ?",
		`"questions":["Quelle clé ?"]`:                               "## À demander\n\nQuelle clé ?",
	} {
		b := newBench(t)
		b.sheetless()
		b.f.set("eclaireur", askQuestions("s", fields))
		b.drain()
		if p, _ := b.s.Project(1); p.LaunchState != "done" || p.LaunchSheet != want {
			t.Errorf("%s : %q", p.LaunchState, p.LaunchSheet)
		}
	}
}
