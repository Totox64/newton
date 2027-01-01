package web_test

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"newton/internal/store"
)

// asking prepares ticket 1 waiting for the answers to the given questions, asked by one run of the Analyst.
func asking(t *testing.T, s *store.Store, texts ...string) (store.Ticket, []store.Question) {
	t.Helper()
	tk := sheet(t, s)
	sub, err := s.CreateSubscription("a", "tok")
	if err != nil {
		t.Fatal(err)
	}
	return tk, ask(t, s, tk.ID, sub.ID, texts...)
}

// ask has one more run of the Analyst ask questions, and leaves the ticket waiting for them.
func ask(t *testing.T, s *store.Store, ticketID, subID int64, texts ...string) []store.Question {
	t.Helper()
	r, err := s.StartRun(ticketID, subID, "analyste", "opus")
	if err != nil {
		t.Fatal(err)
	}
	qs, err := s.AskQuestions(ticketID, r.ID, texts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTicket(ticketID, func(x *store.Ticket) {
		x.Step, x.State, x.Agent = "specification", "question", "analyste"
	}); err != nil {
		t.Fatal(err)
	}
	return qs
}

var threeAsks = []string{"Quelles **commandes** ?", "Quel séparateur ?", "Qui exporte ?"}

// answers is the form of the block for the questions qs, one text each.
func answers(qs []store.Question, texts ...string) url.Values {
	v := url.Values{}
	for i, q := range qs {
		v.Add("question", strconv.FormatInt(q.ID, 10))
		v.Add("answer", texts[i])
	}
	return v
}

func TestBlockShowsEveryQuestion(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	_, qs := asking(t, s, threeAsks...)
	id := func(i int) string { return strconv.FormatInt(qs[i].ID, 10) }
	for _, path := range []string{"/tickets/1", "/a-traiter"} {
		b := main(t, do(h, "GET", path, nil).Body.String())
		inOrder(t, b, `<h2>3 questions de l&#39;Analyste</h2>`,
			`Réponds à toutes : l'agent reprendra une seule fois, avec toutes tes réponses.`,
			`<form class="asks" method="post" action="/tickets/1/repondre">`,
			`<h3 id="titre-`+id(0)+`">Question 1</h3>`, `<strong>commandes</strong>`,
			`<input type="hidden" name="question" value="`+id(0)+`">`, `Ta réponse à la question 1`,
			`<h3 id="titre-`+id(1)+`">Question 2</h3>`, `Quel séparateur ?`, `value="`+id(1)+`">`, `Ta réponse à la question 2`,
			`<h3 id="titre-`+id(2)+`">Question 3</h3>`, `Qui exporte ?`, `value="`+id(2)+`">`, `Ta réponse à la question 3`,
			`Répondre et relancer`)
		if n := strings.Count(b, `<textarea name="answer" rows="3" required maxlength="10000"`); n != 3 {
			t.Error(path, n, "champs de réponse")
		}
		if n := strings.Count(b, "Répondre et relancer"); n != 1 {
			t.Error(path, n, "boutons")
		}
	}
	all := do(h, "GET", "/a-traiter", nil).Body.String()
	if n := strings.Count(main(t, all), `<a class="item`); n != 1 {
		t.Error(n, "éléments dans la liste")
	}
	if !strings.Contains(all, "À traiter · 1<") && !strings.Contains(all, `<span class="count">1</span>`) {
		t.Error("le compteur doit valoir 1")
	}
}

// A block with one question stays as before, but for the number of its question, sent back with the answer.
func TestBlockWithOneQuestionSendsItsNumber(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	_, qs := asking(t, s, "Laquelle ?")
	id := strconv.FormatInt(qs[0].ID, 10)
	b := main(t, do(h, "GET", "/tickets/1", nil).Body.String())
	inOrder(t, b, `<h2>Question de l&#39;Analyste</h2>`, `<input type="hidden" name="question" value="`+id+`">`,
		`<label>Ta réponse <textarea name="answer"`)
	if strings.Contains(b, `class="asks"`) || strings.Contains(b, "Réponds à toutes") {
		t.Error("une seule question : le bloc ne change pas", b)
	}
	if rec := do(h, "POST", "/tickets/1/repondre", answers(qs, " oui ")); rec.Code != http.StatusSeeOther {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if want := []string{"AnswerAll 1 " + id + "=oui"}; !slices.Equal(fe.got(), want) {
		t.Fatal(fe.got())
	}
}

func TestAnswersAreSentOnce(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	_, qs := asking(t, s, threeAsks...)
	rec := do(h, "POST", "/tickets/1/repondre", answers(qs, " Alpha ", "Bêta", "Gamma"))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/tickets/1" {
		t.Fatal(rec.Code, rec.Body.String())
	}
	want := "AnswerAll 1"
	for i, text := range []string{"Alpha", "Bêta", "Gamma"} {
		want += " " + strconv.FormatInt(qs[i].ID, 10) + "=" + text
	}
	if !slices.Equal(fe.got(), []string{want}) {
		t.Fatal(fe.got())
	}
}

// Numbers and answers which do not pair up are refused before the engine.
func TestUnpairedAnswersAreRefused(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	_, qs := asking(t, s, threeAsks...)
	short := answers(qs, "a", "b", "c")
	short["answer"] = short["answer"][:2]
	garbled := answers(qs, "a", "b", "c")
	garbled["question"][1] = "x"
	for _, form := range []url.Values{short, garbled} {
		if rec := do(h, "POST", "/tickets/1/repondre", form); rec.Code != http.StatusUnprocessableEntity {
			t.Error(rec.Code)
		}
	}
	if got := fe.got(); len(got) != 0 {
		t.Fatal(got)
	}
}
