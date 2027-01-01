package store_test

import (
	"slices"
	"testing"

	"newton/internal/store"
)

// questionBench is a ticket in front of the Analyste, with one run.
func questionBench(t *testing.T) (*store.Store, store.Ticket, store.Run) {
	t.Helper()
	s := open(t)
	p, _ := s.CreateProject("p", "u", "main")
	tk, _ := s.CreateTicket(p.ID, "bug", "t", "d")
	sub, _ := s.CreateSubscription("a", "tok")
	r, err := s.StartRun(tk.ID, sub.ID, "analyste", "opus")
	if err != nil {
		t.Fatal(err)
	}
	return s, tk, r
}

func texts(qs []store.Question) []string {
	var out []string
	for _, q := range qs {
		out = append(out, q.Text)
	}
	return out
}

func answersTo(qs []store.Question, text ...string) []store.Answer {
	var out []store.Answer
	for i, q := range qs {
		out = append(out, store.Answer{QuestionID: q.ID, Text: text[i]})
	}
	return out
}

func TestSeveralQuestionsKeepTheirOrder(t *testing.T) {
	s, tk, r := questionBench(t)
	asked, err := s.AskQuestions(tk.ID, r.ID, []string{"Un ?", "Deux ?", "Trois ?"})
	if err != nil || len(asked) != 3 {
		t.Fatal(asked, err)
	}
	want := []string{"Un ?", "Deux ?", "Trois ?"}
	open, err := s.OpenQuestions(tk.ID)
	if err != nil || !slices.Equal(texts(open), want) || !slices.Equal(open, asked) {
		t.Fatal(open, err)
	}
	byRun, err := s.QuestionsByRun(r.ID)
	if err != nil || !slices.Equal(texts(byRun), want) {
		t.Fatal(byRun, err)
	}
	if n, _ := s.RunQuestions(r.ID); n != 3 {
		t.Fatal(n)
	}
	ok, err := s.AnswerQuestions(tk.ID, answersTo(asked, "a", "b", "c"))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	byRun, _ = s.QuestionsByRun(r.ID)
	if byRun[0].Answer != "a" || byRun[1].Answer != "b" || byRun[2].Answer != "c" {
		t.Fatalf("%+v", byRun)
	}
	if open, _ := s.OpenQuestions(tk.ID); len(open) != 0 {
		t.Fatal(open)
	}
}

func TestAnswerQuestionsIsAllOrNothing(t *testing.T) {
	s, tk, r := questionBench(t)
	q, err := s.AskQuestions(tk.ID, r.ID, []string{"Un ?", "Deux ?"})
	if err != nil {
		t.Fatal(err)
	}
	a, b := store.Answer{QuestionID: q[0].ID, Text: "a"}, store.Answer{QuestionID: q[1].ID, Text: "b"}
	refused := func(name string, answers []store.Answer) {
		t.Helper()
		if ok, err := s.AnswerQuestions(tk.ID, answers); err != nil || ok {
			t.Fatal(name, ok, err)
		}
	}
	refused("vide", nil)
	refused("incomplet", []store.Answer{a})
	refused("inconnu", []store.Answer{a, {QuestionID: 999, Text: "x"}})
	refused("en trop", []store.Answer{a, b, {QuestionID: 999, Text: "x"}})
	refused("doublon", []store.Answer{a, a})
	if byRun, _ := s.QuestionsByRun(r.ID); byRun[0].Answer != "" || byRun[1].Answer != "" {
		t.Fatalf("écriture malgré le refus : %+v", byRun)
	}
	if ok, err := s.AnswerQuestions(tk.ID, []store.Answer{b, a}); err != nil || !ok {
		t.Fatal("ordre inversé", ok, err)
	}
	refused("déjà répondu", []store.Answer{a, b})
}

func TestOrphanQuestionStaysOut(t *testing.T) {
	s, tk, r1 := questionBench(t)
	s.AskQuestion(tk.ID, r1.ID, "Orpheline ?")
	r2, _ := s.StartRun(tk.ID, 1, "analyste", "opus")
	q, _ := s.AskQuestions(tk.ID, r2.ID, []string{"Récente ?"})
	if open, _ := s.OpenQuestions(tk.ID); !slices.Equal(texts(open), []string{"Récente ?"}) {
		t.Fatal(open)
	}
	if ok, err := s.AnswerQuestions(tk.ID, answersTo(q, "oui")); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if open, _ := s.OpenQuestions(tk.ID); len(open) != 0 {
		t.Fatal("la vieille question revient :", open)
	}
}

func TestTicketCountsOpenQuestions(t *testing.T) {
	s, tk, r := questionBench(t)
	q, _ := s.AskQuestions(tk.ID, r.ID, []string{"Un ?", "Deux ?", "Trois ?"})
	if g, _ := s.Ticket(tk.ID); g.OpenQuestions != 0 {
		t.Fatal("hors de l'état question :", g.OpenQuestions)
	}
	setState := func(state string) {
		t.Helper()
		if _, err := s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State, x.OpenQuestions = state, 9 }); err != nil {
			t.Fatal(err)
		}
	}
	setState("question")
	if g, _ := s.Ticket(tk.ID); g.OpenQuestions != 3 {
		t.Fatal(g.OpenQuestions)
	}
	if all, _ := s.ActiveTickets(); all[0].OpenQuestions != 3 {
		t.Fatal(all[0].OpenQuestions)
	}
	setState("idle")
	if g, _ := s.Ticket(tk.ID); g.OpenQuestions != 0 {
		t.Fatal(g.OpenQuestions)
	}
	setState("question")
	s.AnswerQuestions(tk.ID, answersTo(q, "a", "b", "c"))
	if g, _ := s.Ticket(tk.ID); g.OpenQuestions != 0 {
		t.Fatal("après réponse :", g.OpenQuestions)
	}
}
