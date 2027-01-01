package web_test

import (
	"html"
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

// A refused sending records nothing, names every question at fault and gives back each text in its field.
func TestRefusedAnswersAreNamedAndKept(t *testing.T) {
	t.Parallel()
	const typed = "Ligne une <script>\nLigne deux & \"trois\""
	const escaped = "Ligne une &lt;script&gt;\nLigne deux &amp; &#34;trois&#34;"
	long := strings.Repeat("é", 10_214)
	cases := []struct {
		name    string
		texts   []string
		message string
		under   map[int]string // error shown under the field of the question at that index
	}{
		{name: "vide", texts: []string{typed, "  ", "Gamma"},
			message: "La réponse à la question 2 est vide.",
			under:   map[int]string{1: "Cette réponse est vide."}},
		{name: "trop longue", texts: []string{typed, "Bêta", long},
			message: "La réponse à la question 3 dépasse 10 000 caractères.",
			under:   map[int]string{2: "Cette réponse fait 10 214 caractères. Le maximum est 10 000."}},
		{name: "deux vides", texts: []string{"", typed, ""},
			message: "Les réponses aux questions 1 et 3 sont vides.",
			under:   map[int]string{0: "Cette réponse est vide.", 2: "Cette réponse est vide."}},
		{name: "vides et longue", texts: []string{"", long, ""},
			message: "Les réponses aux questions 1 et 3 sont vides. La réponse à la question 2 dépasse 10 000 caractères.",
			under: map[int]string{0: "Cette réponse est vide.", 1: "Cette réponse fait 10 214 caractères. Le maximum est 10 000.",
				2: "Cette réponse est vide."}},
	}
	for _, c := range cases {
		h, s, fe, _ := app(t)
		_, qs := asking(t, s, threeAsks...)
		rec := do(h, "POST", "/tickets/1/repondre", answers(qs, c.texts...))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatal(c.name, rec.Code)
		}
		b := main(t, rec.Body.String())
		if got := fe.got(); len(got) != 0 {
			t.Error(c.name, "moteur appelé", got)
		}
		message := html.EscapeString(c.message + " Aucune réponse n'a été enregistrée.")
		if !strings.Contains(rec.Body.String(), message+"</p>") {
			t.Error(c.name, "message absent", message, b)
		}
		if strings.Contains(b, "pas été envoyé") {
			t.Error(c.name, "texte répété hors du formulaire")
		}
		for i, q := range qs {
			id := strconv.FormatInt(q.ID, 10)
			content := ""
			if c.texts[i] != "" {
				content = "\n" + strings.ReplaceAll(c.texts[i], typed, escaped)
			}
			field := `aria-describedby="question-` + id + `">` + content + `</textarea></label>`
			under := `<p class="err" id="erreur-` + id + `">`
			if want, fault := c.under[i]; fault {
				field = `aria-describedby="question-` + id + ` erreur-` + id + `" aria-invalid="true">` + content + `</textarea></label>`
				if !strings.Contains(b, under+want+"</p>") {
					t.Error(c.name, "erreur sous le champ", i+1, b)
				}
			} else if strings.Contains(b, under) {
				t.Error(c.name, "champ sans faute signalé", i+1)
			}
			if !strings.Contains(b, field) {
				t.Error(c.name, "champ", i+1, b)
			}
		}
		if n := strings.Count(b, `aria-invalid="true"`); n != len(c.under) {
			t.Error(c.name, n, "champs fautifs")
		}
	}
}

// With one question, the message stays as before.
func TestRefusedLoneAnswerKeepsItsMessage(t *testing.T) {
	t.Parallel()
	h, s, fe, _ := app(t)
	_, qs := asking(t, s, "Laquelle ?")
	rec := do(h, "POST", "/tickets/1/repondre", answers(qs, "  "))
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "La réponse est vide.</p>") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if b := rec.Body.String(); strings.Contains(b, "à la question 1") || strings.Contains(b, "Aucune réponse") || len(fe.got()) != 0 {
		t.Fatal(b, fe.got())
	}
}

// Texts typed for questions which no longer wait stay readable at the top, never in the fields of newer questions.
func TestStaleAnswersStayReadable(t *testing.T) {
	t.Parallel()
	const notWaiting = "Ce ticket n&#39;est pas en attente de cette action."
	h, s, fe, _ := app(t)
	tk, qs := asking(t, s, threeAsks...)
	send := func(texts ...string) string {
		t.Helper()
		rec := do(h, "POST", "/tickets/1/repondre", answers(qs[:len(texts)], texts...))
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), notWaiting) {
			t.Fatal(rec.Code, rec.Body.String())
		}
		if got := fe.got(); len(got) != 0 {
			t.Fatal("moteur appelé", got)
		}
		return main(t, rec.Body.String())
	}
	top := []string{`<h2>Tes réponses n'ont pas été envoyées</h2>`, `Copie-les si tu veux les réutiliser.`,
		`Réponse à la question 1</p>`, `<p class="unsent">Alpha &lt;b&gt;</p>`,
		`Réponse à la question 3</p>`, `<p class="unsent">Gamma</p>`, `class="head"`}
	check := func(b string) {
		t.Helper()
		inOrder(t, b, top...)
		if strings.Contains(b, "Réponse à la question 2") {
			t.Error("un texte vide n'est pas repris", b)
		}
	}

	// The ticket has gone on.
	var ids []store.Answer
	for _, q := range qs {
		ids = append(ids, store.Answer{QuestionID: q.ID, Text: "déjà"})
	}
	if done, err := s.AnswerQuestions(tk.ID, ids); err != nil || !done {
		t.Fatal(done, err)
	}
	s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State = "running" })
	check(send("Alpha <b>", " ", "Gamma"))

	// The agent has asked new questions since: even a blank text is not what is reported, and their fields stay empty.
	ask(t, s, tk.ID, 1, "Nouvelle une ?", "Nouvelle deux ?", "Nouvelle trois ?")
	b := send("Alpha <b>", " ", "Gamma")
	check(b)
	if n := strings.Count(b, `"></textarea></label>`); n != 3 {
		t.Error(n, "champs neufs vides", b)
	}
	if strings.Contains(b, "aria-invalid") {
		t.Error("les nouveaux champs ne sont pas en faute", b)
	}

	// A single text, for the one new question of a later run.
	ask(t, s, tk.ID, 1, "Dernière ?")
	b = send("Seule")
	inOrder(t, b, `<h2>Ton texte n'a pas été envoyé</h2>`, `<p class="unsent">Seule</p>`, `class="head"`,
		`maxlength="10000"></textarea>`)
}

func TestLabelsSayHowManyQuestionsWait(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		texts                                       []string
		item, link, status, card, key, confirmation string
	}{
		{[]string{"Laquelle ?"}, "Question", "À toi : répondre à la question", "question", "? question",
			"repondre", "Réponse envoyée"},
		{threeAsks, "3 questions", "À toi : répondre aux 3 questions", "3 questions", "? 3 questions",
			"repondre-plusieurs", "Réponses envoyées"},
	} {
		h, s, _, _ := app(t)
		_, qs := asking(t, s, c.texts...)
		page := func(path string) string { return do(h, "GET", path, nil).Body.String() }

		inbox := main(t, page("/a-traiter"))
		inOrder(t, inbox, `<span>`+c.link+`<span class="goto-id">`, `<span class="k question">`+c.item+` · `)
		sheet := main(t, page("/tickets/1"))
		inOrder(t, sheet, `<span class="s wait">`+c.status+`</span>`, `<span>`+c.link+`<span class="goto-id">`)
		if board := main(t, page("/projets/1")); !strings.Contains(board, ">"+c.card+"<") {
			t.Error(c.card, "absent de la carte", board)
		}

		form := answers(qs, c.texts...)
		form.Set("de", "kanban")
		rec := do(h, "POST", "/tickets/1/repondre", form)
		to := "/projets/1?fait=" + c.key + "&ticket=1"
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != to {
			t.Fatal(rec.Code, rec.Header().Get("Location"))
		}
		if b := page(to); !strings.Contains(b, `</span> `+c.confirmation+`</b>`) {
			t.Error(c.confirmation, "absente", b)
		}
	}
}

func TestJournalListsEveryQuestion(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	tk, qs := asking(t, s, threeAsks...)
	journal := func() string { return main(t, do(h, "GET", "/tickets/1/journal", nil).Body.String()) }
	entry := func(question string, rest ...string) []string {
		return append([]string{`<p class="muted">Question de l&#39;Analyste</p>`, question}, rest...)
	}
	const waiting = "En attente de ta réponse."
	b := journal()
	inOrder(t, b, slices.Concat(entry("<strong>commandes</strong>", waiting), entry("Quel séparateur ?", waiting),
		entry("Qui exporte ?", waiting))...)
	if n := strings.Count(b, `<div class="qa">`); n != 3 {
		t.Error(n, "entrées")
	}

	var all []store.Answer
	for i, text := range []string{"Alpha", "Bêta", "Gamma"} {
		all = append(all, store.Answer{QuestionID: qs[i].ID, Text: text})
	}
	if done, err := s.AnswerQuestions(tk.ID, all); err != nil || !done {
		t.Fatal(done, err)
	}
	b = journal()
	inOrder(t, b, slices.Concat(entry("<strong>commandes</strong>", "Alpha"), entry("Quel séparateur ?", "Bêta"),
		entry("Qui exporte ?", "Gamma"))...)
	if n := strings.Count(b, `<div class="qa">`); n != 3 || strings.Contains(b, waiting) {
		t.Error(n, "entrées après l'envoi", b)
	}
}
