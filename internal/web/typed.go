package web

import (
	"net/http"
	"path"
	"slices"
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
}

func typedOf(r *http.Request) typedText {
	action := path.Base(r.URL.Path)
	form, ok := typedForms[action]
	if !ok {
		return typedText{}
	}
	v := typedText{Action: action, Text: r.PostFormValue(form.field)}
	if action == "modifier" {
		v.Part = r.PostFormValue("part")
	}
	return v
}

// Refused tells whether the form of action has just been refused: it is then shown unfolded.
func (v actionView) Refused(action string) bool { return v.Typed.Action == action }

// Field is the content of the textarea of action. The newline in front of it is the one a browser drops.
func (v actionView) Field(action string) string {
	if !v.Refused(action) || v.Typed.Text == "" {
		return ""
	}
	return "\n" + v.Typed.Text
}

// unsentText is a refused text whose form is no longer shown.
type unsentText struct{ Label, Text string }

func (v actionView) unsent() *unsentText {
	form, ok := typedForms[v.Typed.Action]
	if !ok || v.Typed.Text == "" {
		return nil
	}
	// A question block without its question shows no form.
	if slices.Contains(form.shownFor, v.Kind) && (v.Kind != "question" || v.Question != nil) {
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
