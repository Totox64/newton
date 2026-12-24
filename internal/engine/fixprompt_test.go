package engine_test

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/forge"
	"newton/internal/runner"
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

// fixRun is what a Developer or Reviewer run saw when it started.
type fixRun struct {
	prompt string
	sheet  string // content of the full sheet file, empty if there is none
	passes map[string][]store.Pass
}

func TestFixRunsGetReducedPrompt(t *testing.T) {
	for _, c := range []struct {
		name   string
		status forge.Status
	}{
		{"CI rouge", forge.Status{State: "OPEN", Mergeable: "MERGEABLE", Checks: []forge.Check{{Name: "test", Bucket: "fail"}}}},
		{"conflit", forge.Status{State: "OPEN", Mergeable: "CONFLICTING"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Not parallel: gitIdentity changes the environment of the process.
			b, _ := reviewBench(t)
			b.ff.set(c.status, open("pending"))
			result := func(section, verdict string) runner.Result {
				r := out("")
				r.Structured = []byte(fmt.Sprintf(`{"status":"done","section":%q,"verdict":%q}`, section, verdict))
				return r
			}
			b.f.set("analyste", result("SPEC-UN", ""))
			b.f.set("architecte", result("ARCHI-UN", ""))
			b.f.set("testeur", result("RECETTE-UN", "ok"))
			b.f.set("developpeur", result("DEV-UN", ""), result("DEV-DEUX", ""), result("DEV-TROIS", ""), result("DEV-QUATRE", ""))
			b.f.set("relecteur", result("REVUE-UN", "retour"), result("REVUE-DEUX", "ok"),
				result("REVUE-TROIS", "retour"), result("REVUE-QUATRE", "ok"))
			tk := b.ticket(t, "feature", "Filtre")
			path := filepath.Join(b.e.PiecesDir(tk.ID), "newton", "fiche.md")
			seen := map[string][]fixRun{}
			see := func(agent string) {
				calls := b.f.callsOf(agent)
				sheet, _ := os.ReadFile(path)
				passes, err := b.s.Passes(tk.ID)
				if err != nil {
					t.Error(err)
				}
				seen[agent] = append(seen[agent], fixRun{calls[len(calls)-1].Prompt, string(sheet), passes})
			}
			commits := 0
			b.f.do("developpeur", func(dir string) {
				see("developpeur")
				commits++
				commitFile(t, dir, "code.txt", strings.Repeat("x\n", commits))
			})
			b.f.do("relecteur", func(string) { see("relecteur") })
			b.drain()
			b.poll()
			dev, rev := seen["developpeur"], seen["relecteur"]
			if len(dev) != 4 || len(rev) != 4 {
				t.Fatalf("%d développements et %d revues", len(dev), len(rev))
			}
			for _, r := range append(dev[:2:2], rev[:2]...) {
				if r.sheet != "" || strings.Contains(r.prompt, "Parties omises") {
					t.Errorf("fiche réduite avant le correctif :\n%s", r.prompt)
				}
			}
			for _, r := range append(dev[2:4:4], rev[2:]...) {
				if !strings.Contains(r.prompt, "est dans "+path+" :") || strings.Contains(r.prompt, "ARCHI-UN") {
					t.Errorf("consigne du correctif :\n%s", r.prompt)
				}
				for part, passes := range r.passes {
					for _, p := range passes {
						if !strings.Contains(r.sheet, p.Content) {
							t.Errorf("%s, passe %d absente du fichier :\n%s", part, p.Number, r.sheet)
						}
					}
				}
				for _, s := range []string{"# Fiche — Spec", "SPEC-UN", "ARCHI-UN", "DEV-UN", "DEV-DEUX", "REVUE-UN", "REVUE-DEUX", "RECETTE-UN"} {
					if !strings.Contains(r.sheet, s) {
						t.Errorf("%q absent du fichier :\n%s", s, r.sheet)
					}
				}
			}
			if strings.Contains(dev[2].prompt, "# Fiche — Revue") {
				t.Errorf("revue donnée au premier correctif :\n%s", dev[2].prompt)
			}
			if !strings.Contains(dev[3].prompt, "REVUE-TROIS") || strings.Contains(dev[3].prompt, "REVUE-DEUX") {
				t.Errorf("revue du renvoi :\n%s", dev[3].prompt)
			}
			// The pieces page only lists the files at the root: the sheet must not be one of them.
			entries, err := os.ReadDir(b.e.PiecesDir(tk.ID))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.Type().IsRegular() {
					t.Error("fichier à la racine des pièces :", e.Name())
				}
			}
		})
	}
}

// Whatever an agent left at the place of the sheet, writing it never writes through a link.
func TestFixSheetDoesNotFollowLinks(t *testing.T) {
	t.Parallel()
	for _, linked := range []string{"newton", filepath.Join("newton", "fiche.md")} {
		b := newBench(t)
		b.happy()
		tk := b.ticket(t, "feature", "Filtre")
		b.s.UpdateTicket(tk.ID, func(x *store.Ticket) {
			x.Step, x.Agent, x.State, x.CIFix = "developpement", "developpeur", "idle", true
		})
		outside := t.TempDir()
		target := filepath.Join(outside, "fiche.md")
		if err := os.WriteFile(target, []byte("intact"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(b.e.PiecesDir(tk.ID), linked)
		os.MkdirAll(filepath.Dir(link), 0o700)
		dest := outside
		if linked != "newton" {
			dest = target
		}
		if err := os.Symlink(dest, link); err != nil {
			t.Fatal(err)
		}
		b.drain()
		if got, _ := os.ReadFile(target); string(got) != "intact" {
			t.Errorf("%s : écrit à travers le lien : %q", linked, got)
		}
		fi, err := os.Lstat(filepath.Join(b.e.PiecesDir(tk.ID), "newton", "fiche.md"))
		if err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s : fiche non écrite : %v", linked, err)
		}
	}
}

// TestFixPromptSize measures what the reduced prompt saves, on a made-up sheet with parts as long as real ones.
func TestFixPromptSize(t *testing.T) {
	t.Parallel()
	first := map[string]int{"spec": 7000, "design": 4000, "architecture": 6000, "developpement": 5000, "revue": 4000, "recette": 5000}
	for _, agent := range []string{"developpeur", "relecteur"} {
		b := fixBrief(agent, "ci")
		b.Ticket.Feedback = strings.Repeat("j", 3000)
		b.LaunchSheet = strings.Repeat("l", 3000)
		for part, passes := range b.Passes {
			for i := range passes {
				size := 2000 // later passes only hold changes
				if i == 0 {
					size = first[part]
				}
				passes[i].Content = strings.Repeat("x", size)
			}
			b.Sections[part] = passes[len(passes)-1].Content
		}
		after := len(engine.BuildPrompt(b))
		b.SheetFile = ""
		before := len(engine.BuildPrompt(b))
		t.Logf("%s : %d octets avant, %d après (-%d %%)", agent, before, after, 100*(before-after)/before)
		if after >= before {
			t.Errorf("%s : la consigne n'est pas plus petite", agent)
		}
	}
}
