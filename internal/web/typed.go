package web

import (
	"net/http"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"newton/internal/store"
)

// The text of a refused action is not lost: it goes back into its form if the sheet still shows it, and otherwise
// stays readable at the top of the sheet.

// typedForms describes the actions that carry a free text, by the last element of their address: the field that
// holds it, its name, and the pending kinds whose block shows the form.
var typedForms = map[string]struct {
	field, label string
	shownFor     []string
}{
	"repondre":            {"answer", "Répondre", []string{"question"}},
	"modifier":            {"comment", "Demander une modification", []string{"maquette", "architecture", "spec"}},
	"renvoyer":            {"comment", "Renvoyer au développement", []string{"recette", "cifiles", "nocommit"}},
	"rejeter-proposition": {"reason", "Rejeter la proposition", []string{"proposition"}},
}

// typedText is what was typed in a refused form, the zero value when nothing was refused.
type typedText struct {
	Action string // key of typedForms
	Text   string // as typed
	Part   string // part to redo, for "modifier"
	// Answers are the texts of "repondre" with the questions they answer, in the order of the form. Nil for a form
	// which does not number its questions.
	Answers []store.Answer
}

func typedOf(r *http.Request) typedText {
	action := path.Base(r.URL.Path)
	form, ok := typedForms[action]
	if !ok {
		return typedText{}
	}
	v := typedText{Action: action, Text: r.PostFormValue(form.field)}
	if action == "repondre" {
		v.Answers = typedAnswers(r)
	}
	if action == "modifier" {
		v.Part = r.PostFormValue("part")
	}
	return v
}

// Refused tells whether the form of action has just been refused: it is then shown unfolded.
func (v actionView) Refused(action string) bool { return v.Typed.Action == action }

// Field is the content of the textarea of action. The newline in front of it is the one a browser drops.
func (v actionView) Field(action string) string {
	if !v.Refused(action) {
		return ""
	}
	return fieldContent(v.Typed.Text)
}

func fieldContent(text string) string {
	if text == "" {
		return ""
	}
	return "\n" + text
}

// typedFor is the refused text of the question. A text only goes back into a field when the form named exactly the
// questions of the block: otherwise all of them are shown at the top of the sheet. A form without numbers answers a
// lone question.
func (v actionView) typedFor(id int64) (string, bool) {
	switch {
	case !v.Refused("repondre") || v.Kind != "question":
	case v.Typed.Answers == nil:
		return v.Typed.Text, len(v.Questions) == 1
	case sameQuestions(v.Typed.Answers, v.Questions):
		for _, a := range v.Typed.Answers {
			if a.QuestionID == id {
				return a.Text, true
			}
		}
	}
	return "", false
}

// Answer is the content of the textarea of a question.
func (v actionView) Answer(id int64) string {
	text, _ := v.typedFor(id)
	return fieldContent(text)
}

// Fault says under the field of a question why its refused text cannot be recorded, "" if it can.
func (v actionView) Fault(id int64) string {
	text, typed := v.typedFor(id)
	if !typed {
		return ""
	}
	switch textFault(text) {
	case faultEmpty:
		return "Cette réponse est vide."
	case faultLong:
		length := utf8.RuneCountInString(strings.TrimSpace(text))
		return "Cette réponse fait " + thousands(int64(length)) + " caractères. Le maximum est 10 000."
	}
	return ""
}

// unsentText is a refused text whose form is no longer shown. Answers replaces it for the answers to several questions.
type unsentText struct {
	Label, Text string
	Answers     []unsentAnswer
}

type unsentAnswer struct {
	Number int
	Text   string
}

func (v actionView) unsent() *unsentText {
	form, ok := typedForms[v.Typed.Action]
	if !ok {
		return nil
	}
	if len(v.Typed.Answers) > 1 {
		if _, shown := v.typedFor(v.Typed.Answers[0].QuestionID); shown {
			return nil
		}
		var answers []unsentAnswer
		for i, a := range v.Typed.Answers {
			if strings.TrimSpace(a.Text) != "" {
				answers = append(answers, unsentAnswer{Number: number(i), Text: a.Text})
			}
		}
		if answers == nil {
			return nil
		}
		return &unsentText{Answers: answers}
	}
	if v.Typed.Text == "" {
		return nil
	}
	shown := slices.Contains(form.shownFor, v.Kind)
	// The question block shows a text only in the field of its own question.
	if shown && v.Typed.Action == "repondre" {
		shown = len(v.Questions) > 0
		if shown {
			_, shown = v.typedFor(v.Questions[0].ID)
		}
	}
	if shown {
		return nil
	}
	label := form.label
	for _, p := range sheetParts {
		if p.key == v.Typed.Part {
			label += " · partie " + p.title
		}
	}
	return &unsentText{Label: label, Text: v.Typed.Text}
}
