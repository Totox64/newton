package engine_test

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/store"
)

var update = flag.Bool("update", false, "rewrite testdata/prompts.golden from the current prompts")

// passCounts is the number of passes of each part of the test sheet.
var passCounts = map[string]int{"spec": 2, "design": 1, "architecture": 2, "developpement": 3, "revue": 3, "recette": 2}

var passTags = map[string]string{"spec": "SPEC", "design": "DESIGN", "architecture": "ARCHI",
	"developpement": "DEV", "revue": "REVUE", "recette": "RECETTE"}

// sheetBrief is a brief with a sheet of several passes, each with its own text, and everything that is not the sheet.
func sheetBrief(agent string) engine.Brief {
	b := engine.Brief{
		Project: store.Project{Name: "boutique", DefaultBranch: "main"},
		Ticket: store.Ticket{ID: 7, Kind: "feature", Title: "Total faux", Description: "La TVA est doublée.",
			Branch: "newton/7-total-faux", Capture: store.CaptureName, PortBase: 20000},
		Agent: agent, PiecesDir: "/data/pieces/7",
		UserPieces: []string{"erreur.log"}, UserPiecesDir: "/data/pieces/7/utilisateur",
		QA:          []store.Question{{Text: "Arrondi au centime ?", Answer: "Oui, au centime."}},
		LaunchSheet: "LANCEMENT-TEXTE",
		Sections:    map[string]string{}, Passes: map[string][]store.Pass{},
	}
	for part, n := range passCounts {
		for i := 1; i <= n; i++ {
			text := fmt.Sprintf("%s-P%d", passTags[part], i)
			b.Passes[part] = append(b.Passes[part], store.Pass{Number: i, Content: text, Current: i == n})
			b.Sections[part] = text
		}
	}
	if agent == "relecteur" {
		b.TouchedTests = []string{"total_test.go"}
	}
	return b
}

// The golden file was written by the code that preceded the reduced prompt of fixes.
func TestPromptOutsideFixIsUnchanged(t *testing.T) {
	t.Parallel()
	var got strings.Builder
	for _, agent := range []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur"} {
		fmt.Fprintf(&got, "\n@@@@@ %s\n%s", agent, engine.BuildPrompt(sheetBrief(agent)))
	}
	b := sheetBrief("relecteur")
	b.ReviewBase, b.ReviewAfter = "abc123", "relecteur"
	fmt.Fprintf(&got, "\n@@@@@ revue après correction\n%s", engine.BuildPrompt(b))
	const golden = "testdata/prompts.golden"
	if *update {
		if err := os.WriteFile(golden, []byte(got.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != string(want) {
		t.Errorf("consigne hors correctif modifiée :\n%s", got.String())
	}
}

const sheetFile = "/data/pieces/7/newton/fiche.md"

// fixBrief is sheetBrief for a run fixing a CI failure or a conflict (from is "ci" or "conflit").
func fixBrief(agent, from string) engine.Brief {
	b := sheetBrief(agent)
	b.Ticket.CIFix, b.Ticket.Feedback, b.Ticket.FeedbackFrom = true, "DETAIL-"+from, from
	b.SheetFile = sheetFile
	if agent == "relecteur" {
		b.FixBase, b.FixFiles = "abc123", []string{"a.go"}
	}
	return b
}

func TestFixPrompt(t *testing.T) {
	t.Parallel()
	common := []string{"La TVA est doublée.", "# Fiche — Spec", "SPEC-P1", "SPEC-P2", "Passe 2 (changements depuis la passe 1)",
		"# Fiche — Développement", "Passe 3 (changements depuis la passe 2)", "DEV-P3",
		"Arrondi au centime ?", "Oui, au centime.", "erreur.log", "/data/pieces/7/utilisateur", "/data/pieces/7/auditeur/capture.png",
		"20000 à 20009", "Dossier des pièces du ticket (maquettes, captures) : /data/pieces/7",
		"# Parties omises de la fiche", sheetFile, "en cas de besoin", "- Développement : passes 1 à 2"}
	absent := []string{"DESIGN-P", "ARCHI-P", "RECETTE-P", "DEV-P1", "DEV-P2", "REVUE-P1", "REVUE-P2",
		"# Fiche — Design", "# Fiche — Architecture", "# Fiche — Recette"}
	for _, from := range []string{"ci", "conflit"} {
		title := map[string]string{"ci": "Échec de la CI", "conflit": "Conflit avec la branche principale"}[from]
		for _, c := range []struct {
			name, agent     string
			returned        bool
			present, absent []string
		}{
			{"developpeur", "developpeur", false,
				[]string{"LANCEMENT-TEXTE", "- parties entières : Design, Architecture, Revue, Recette\n",
					"« developpement »", "Ce sera la passe 4 de ta partie : ne rends que ce qui change depuis la passe 3"},
				[]string{"# Fiche — Revue", "REVUE-P3", "- Revue :", "# Correctif de CI"}},
			{"developpeur renvoyé", "developpeur", true,
				[]string{"LANCEMENT-TEXTE", "- parties entières : Design, Architecture, Recette\n", "- Revue : passes 1 à 2",
					"# Fiche — Revue", "Passe 3 (changements depuis la passe 2)", "REVUE-P3", "Ce sera la passe 4"},
				nil},
			{"relecteur", "relecteur", false,
				[]string{"- parties entières : Design, Architecture, Recette\n", "- Revue : passes 1 à 2", "# Fiche — Revue", "REVUE-P3",
					"« revue »", "Ce sera la passe 4", "- total_test.go", "# Correctif de CI ou de conflit", "git diff abc123..HEAD -- a.go"},
				[]string{"LANCEMENT-TEXTE"}},
		} {
			b := fixBrief(c.agent, from)
			b.FixReturned = c.returned
			p := engine.BuildPrompt(b)
			for _, s := range append(append([]string{title, "DETAIL-" + from}, common...), c.present...) {
				if !strings.Contains(p, s) {
					t.Errorf("%s, %s : %q absent :\n%s", from, c.name, s, p)
				}
			}
			for _, s := range append(append([]string{}, absent...), c.absent...) {
				if strings.Contains(p, s) {
					t.Errorf("%s, %s : %q présent :\n%s", from, c.name, s, p)
				}
			}
		}
	}
}

// A single omitted pass is named in the singular, and a part without recorded passes is kept as it is.
func TestFixPromptOneOmittedPass(t *testing.T) {
	t.Parallel()
	b := fixBrief("developpeur", "ci")
	b.Passes["developpement"] = b.Passes["developpement"][:2]
	b.Passes["developpement"][1].Current = true
	delete(b.Passes, "spec")
	p := engine.BuildPrompt(b)
	for _, s := range []string{"- Développement : passe 1\n", "Passe 2 (changements depuis la passe 1)", "# Fiche — Spec\n\nSPEC-P2\n"} {
		if !strings.Contains(p, s) {
			t.Errorf("%q absent :\n%s", s, p)
		}
	}
}
