package engine_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/workflow"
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

// threeAnswers answers the pending questions of a ticket, in order.
func (b *bench) threeAnswers(t *testing.T, ticketID int64, texts ...string) []store.Answer {
	t.Helper()
	open, err := b.s.OpenQuestions(ticketID)
	if err != nil || len(open) != len(texts) {
		t.Fatalf("%+v %v", open, err)
	}
	var out []store.Answer
	for i, q := range open {
		out = append(out, store.Answer{QuestionID: q.ID, Text: texts[i]})
	}
	return out
}

// inOrder reports whether every part is in text, each one after the previous one.
func inOrder(text string, parts ...string) bool {
	for _, p := range parts {
		i := strings.Index(text, p)
		if i < 0 {
			return false
		}
		text = text[i+len(p):]
	}
	return true
}

// askedBench is a bench whose Analyste asked three questions, then succeeds or plays then.
func askedBench(t *testing.T, then ...runner.Result) (*bench, store.Ticket) {
	t.Helper()
	b := newBench(t)
	b.happy()
	if len(then) == 0 {
		then = []runner.Result{out("")}
	}
	b.f.set("analyste", append([]runner.Result{askQuestions("s1", threeQuestions)}, then...)...)
	tk := b.ticket(t, "feature", "A")
	b.drain()
	return b, tk
}

func TestAnswerAllResumesOnce(t *testing.T) {
	t.Parallel()
	b, tk := askedBench(t)
	answers := b.threeAnswers(t, tk.ID, " Alpha ", "Bravo", "Charlie")
	if err := b.e.AnswerAll(tk.ID, answers); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "idle" || got.Motive != store.MotiveQuestion {
		t.Fatalf("%+v", got)
	}
	if err := b.e.AnswerAll(tk.ID, answers); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal("second envoi :", err)
	}
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "s1" {
		t.Fatalf("%+v", c)
	}
	if !inOrder(c[1].Prompt, "# Question 1", "> Un ?", "Alpha", "# Question 2", "> Deux ?", "Bravo", "# Question 3", "> Trois ?", "Charlie") {
		t.Fatal(c[1].Prompt)
	}
	// The next agent reads each question and its answer on their own lines.
	p := b.f.callsOf("architecte")[0].Prompt
	for _, want := range []string{"- Question : Un ?\n  Réponse : Alpha\n", "- Question : Deux ?\n  Réponse : Bravo\n", "- Question : Trois ?\n  Réponse : Charlie\n"} {
		if !strings.Contains(p, want) {
			t.Fatal(p)
		}
	}
}

func TestAnswerAllRefusesWithoutWriting(t *testing.T) {
	t.Parallel()
	b, tk := askedBench(t)
	answers := b.threeAnswers(t, tk.ID, "Alpha", "  ", "Charlie")
	if err := b.e.AnswerAll(tk.ID, answers); err == nil {
		t.Fatal("réponse vide acceptée")
	}
	if err := b.e.AnswerAll(tk.ID, answers[:1]); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal("lot incomplet :", err)
	}
	// A single answer without its question cannot tell which of the three it answers.
	if err := b.e.Answer(tk.ID, "Alpha"); !errors.Is(err, workflow.ErrNotWaiting) {
		t.Fatal("réponse sans numéro :", err)
	}
	if qa, _ := b.s.AnsweredQuestions(tk.ID); len(qa) != 0 {
		t.Fatalf("%+v", qa)
	}
	if got, _ := b.s.Ticket(tk.ID); got.State != "question" {
		t.Fatalf("%+v", got)
	}
}

func TestOnlyNewQuestionsAreAnsweredAfterResume(t *testing.T) {
	t.Parallel()
	b, tk := askedBench(t, askQuestions("s1", `"questions":["Alors quatre ?"]`), out(""))
	if err := b.e.AnswerAll(tk.ID, b.threeAnswers(t, tk.ID, "Alpha", "Bravo", "Charlie")); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if got, _ := b.s.Ticket(tk.ID); got.State != "question" || got.OpenQuestions != 1 {
		t.Fatalf("%+v", got)
	}
	if err := b.e.Answer(tk.ID, "Delta"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if c := b.f.callsOf("analyste"); len(c) != 3 || c[2].Prompt != "Delta" {
		t.Fatalf("%+v", c)
	}
}

func TestAnswersUnderAnotherSubscriptionAreListed(t *testing.T) {
	t.Parallel()
	b, tk := askedBench(t)
	if err := b.e.AnswerAll(tk.ID, b.threeAnswers(t, tk.ID, "Alpha", "Bravo", "Charlie")); err != nil {
		t.Fatal(err)
	}
	b.s.CreateSubscription("autre", "tokB")
	b.s.SetExhaustedUntil(1, b.clock().Add(time.Hour).Unix())
	b.drain()
	c := b.f.callsOf("analyste")
	if len(c) != 2 || c[1].Resume != "" || c[1].Token != "tokB" {
		t.Fatalf("%+v", c)
	}
	if !inOrder(c[1].Prompt, "Questions déjà posées", "- Question : Un ?\n  Réponse : Alpha", "- Question : Deux ?\n  Réponse : Bravo",
		"- Question : Trois ?\n  Réponse : Charlie") {
		t.Fatal(c[1].Prompt)
	}
}

// A question recorded before the update is a single row, answered by a form which carries no number.
func TestQuestionAskedBeforeUpdateIsAnswerable(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	tk := b.ticket(t, "feature", "A")
	run, err := b.s.StartRun(tk.ID, 1, "analyste", "fable")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.s.FinishRun(run.ID, "question", store.RunOutcome{SessionID: "vieille"}); err != nil {
		t.Fatal(err)
	}
	b.s.AskQuestion(tk.ID, run.ID, "Avant la mise à jour ?")
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.Agent, x.State = "specification", "analyste", "question" })
	if err := b.e.Answer(tk.ID, "oui"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	if c := b.f.callsOf("analyste"); len(c) != 1 || c[0].Resume != "vieille" || c[0].Prompt != "oui" {
		t.Fatalf("%+v", c)
	}
}
