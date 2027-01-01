package engine_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"newton/internal/engine"
	"newton/internal/skill"
	"newton/internal/store"
)

func brief(agent string) engine.Brief {
	return engine.Brief{
		Project: store.Project{Name: "boutique", DefaultBranch: "main"},
		Ticket:  store.Ticket{ID: 7, Kind: "bug", Title: "Total faux", Description: "La TVA est doublée.", Branch: "newton/7-total-faux"},
		Agent:   agent, PiecesDir: "/data/pieces/7",
		Sections: map[string]string{"spec": "SPEC-TEXTE", "architecture": "ARCHI-TEXTE", "revue": "REVUE-TEXTE"},
		QA:       []store.Question{{Text: "Arrondi au centime ?", Answer: "Oui, au centime."}},
	}
}

func TestBuildPromptCarriesTheFiche(t *testing.T) {
	t.Parallel()
	p := engine.BuildPrompt(brief("developpeur"))
	for _, s := range []string{"boutique", "#7", "bug", "Total faux", "La TVA est doublée.", "SPEC-TEXTE", "ARCHI-TEXTE", "REVUE-TEXTE",
		"Arrondi au centime ?", "Oui, au centime.", "/data/pieces/7", "newton/7-total-faux", "main"} {
		if !strings.Contains(p, s) {
			t.Errorf("%q absent de la consigne", s)
		}
	}
	// L'ordre suit le workflow : la spec avant l'architecture, avant la revue.
	if !(strings.Index(p, "SPEC-TEXTE") < strings.Index(p, "ARCHI-TEXTE") && strings.Index(p, "ARCHI-TEXTE") < strings.Index(p, "REVUE-TEXTE")) {
		t.Fatal("ordre des parties")
	}
}

func TestBuildPromptFeedback(t *testing.T) {
	t.Parallel()
	b := brief("analyste")
	b.Ticket.Feedback = "Ajoute le cas des remises."
	p := engine.BuildPrompt(b)
	if !strings.Contains(p, "Ajoute le cas des remises.") || !strings.Contains(p, "Commentaire de l'utilisateur") {
		t.Fatal(p)
	}
	// Une modification demandée : l'agent reçoit sa propre partie actuelle pour la corriger.
	if !strings.Contains(p, "SPEC-TEXTE") {
		t.Fatal("la partie à corriger est absente")
	}
	if strings.Contains(engine.BuildPrompt(brief("analyste")), "Commentaire de l'utilisateur") {
		t.Fatal("commentaire fantôme")
	}
}

func TestBuildPromptSaysWhatToProduce(t *testing.T) {
	t.Parallel()
	for agent, part := range map[string]string{"analyste": "spec", "architecte": "architecture", "testeur": "recette"} {
		if p := engine.BuildPrompt(brief(agent)); !strings.Contains(p, "« "+part+" »") {
			t.Errorf("%s: partie attendue non nommée", agent)
		}
	}
}

func TestBuildPromptWithEmptyFiche(t *testing.T) {
	t.Parallel()
	b := brief("analyste")
	b.Sections, b.QA = nil, nil
	p := engine.BuildPrompt(b)
	if strings.Contains(p, "Questions déjà posées") || !strings.Contains(p, "La TVA est doublée.") {
		t.Fatal(p)
	}
}

func TestParseOutcome(t *testing.T) {
	t.Parallel()
	o, err := engine.ParseOutcomeForTest(json.RawMessage(`{"status":"done","section":"x","touches_ui":true,"verdict":"retour"}`))
	if err != nil || o.Status != "done" || o.Section != "x" || !o.TouchesUI || o.Verdict != "retour" {
		t.Fatalf("%+v %v", o, err)
	}
	d, err := engine.ParseOutcomeForTest(json.RawMessage(`{"status":"done","section":"x","pr_title":"fix(a): b"}`))
	if err != nil || d.PRTitle != "fix(a): b" {
		t.Fatalf("%+v %v", d, err)
	}
	a, err := engine.ParseOutcomeForTest(json.RawMessage(`{"status":"done","section":"x","steps":12}`))
	if err != nil || a.Steps != 12 || d.Steps != 0 {
		t.Fatalf("%+v %+v %v", a, d, err)
	}
	q, err := engine.ParseOutcomeForTest(json.RawMessage(`{"status":"question","question":"15 minutes ?"}`))
	if err != nil || !slices.Equal(q.Questions, []string{"15 minutes ?"}) {
		t.Fatalf("%+v %v", q, err)
	}
	for _, raw := range []string{``, `pas du json`, `null`} {
		if _, err := engine.ParseOutcomeForTest(json.RawMessage(raw)); err == nil {
			t.Errorf("%q accepté", raw)
		}
	}
}

func TestBuildPromptFeedbackOrigin(t *testing.T) {
	t.Parallel()
	for from, title := range map[string]string{
		"spec":     "demande de modification de la spécification",
		"recette":  "renvoi depuis la recette",
		"ci":       "Échec de la CI",
		"conflit":  "Conflit avec la branche principale",
		"cifiles":  "fichiers de CI refusés",
		"nocommit": "aucun commit",
	} {
		b := brief("developpeur")
		b.Ticket.Feedback, b.Ticket.FeedbackFrom = "DETAIL", from
		if p := engine.BuildPrompt(b); !strings.Contains(p, title) || !strings.Contains(p, "DETAIL") {
			t.Errorf("%s : titre %q absent", from, title)
		}
	}
}

func TestBuildPromptTouchedTestsAndFix(t *testing.T) {
	t.Parallel()
	b := brief("relecteur")
	b.TouchedTests = []string{"total_test.go", "tests/x.py"}
	b.FixBase, b.FixFiles = "abc123", []string{"a.go", "b.go"}
	p := engine.BuildPrompt(b)
	for _, s := range []string{"Tests existants modifiés ou supprimés", "- total_test.go", "- tests/x.py", "git diff abc123..HEAD -- a.go b.go"} {
		if !strings.Contains(p, s) {
			t.Errorf("%q absent", s)
		}
	}
	if p := engine.BuildPrompt(brief("relecteur")); strings.Contains(p, "Tests existants modifiés") || strings.Contains(p, "git diff") {
		t.Error("rubriques présentes sans objet")
	}
}

func TestBuildPromptFixLimitedToTicketFiles(t *testing.T) {
	t.Parallel()
	b := brief("relecteur")
	b.FixBase, b.FixFiles = "abc123", []string{"a.go", "b.go"}
	p := engine.BuildPrompt(b)
	if !strings.Contains(p, "-- a.go b.go") || !strings.Contains(p, "origin/main") {
		t.Fatalf("consigne du correctif : %s", p)
	}
	b.FixFiles = nil
	if p := engine.BuildPrompt(b); strings.Contains(p, "git diff abc123..HEAD") || !strings.Contains(p, "ne change plus aucun fichier") {
		t.Fatalf("liste vide : %s", p)
	}
}

func TestBuildPromptLaunchSheet(t *testing.T) {
	t.Parallel()
	b := brief("testeur")
	b.LaunchSheet = "make run"
	if p := engine.BuildPrompt(b); !strings.Contains(p, "# Fiche de lancement du projet") || !strings.Contains(p, "make run") {
		t.Fatal("fiche absente")
	}
	if p := engine.BuildPrompt(brief("developpeur")); !strings.Contains(p, "La fiche de lancement n'est pas encore écrite") {
		t.Fatal("absence de fiche non signalée")
	}
	if p := engine.BuildPrompt(brief("analyste")); strings.Contains(p, "fiche de lancement") {
		t.Fatal("fiche proposée à l'Analyste")
	}
}

func TestBuildPromptUserPieces(t *testing.T) {
	t.Parallel()
	for _, agent := range []string{"analyste", "designer", "architecte", "developpeur", "relecteur", "testeur"} {
		b := brief(agent)
		b.UserPieces, b.UserPiecesDir = []string{"capture.png", "erreur.log"}, "/data/pieces/7/utilisateur"
		p := engine.BuildPrompt(b)
		for _, s := range []string{"Pièces jointes par l'utilisateur", "capture.png", "erreur.log", "fournis par l'utilisateur", "/data/pieces/7/utilisateur"} {
			if !strings.Contains(p, s) {
				t.Errorf("%s : %q absent", agent, s)
			}
		}
		p = engine.BuildPrompt(brief(agent))
		if strings.Contains(p, "Pièces jointes") || strings.Contains(p, "fournis par l'utilisateur") {
			t.Errorf("%s : pièces fantômes", agent)
		}
	}
}

// La capture d'une proposition validée est annoncée aux agents du ticket, et seulement quand il y en a une.
func TestPromptAnnouncesTheCapture(t *testing.T) {
	t.Parallel()
	b := engine.Brief{Project: store.Project{Name: "p"}, Ticket: store.Ticket{ID: 4, Kind: "bug", Title: "t"}, Agent: "analyste", PiecesDir: "/d/pieces/4"}
	if got := engine.BuildPrompt(b); strings.Contains(got, "capture.png") || strings.Contains(got, "Capture jointe") {
		t.Fatal(got)
	}
	b.Ticket.Capture = store.CaptureName
	if got := engine.BuildPrompt(b); !strings.Contains(got, "Capture jointe") || !strings.Contains(got, "/d/pieces/4/auditeur/capture.png") {
		t.Fatal(got)
	}
}

func TestBuildPromptGivesEveryPass(t *testing.T) {
	t.Parallel()
	b := brief("developpeur")
	b.Sections = map[string]string{"developpement": "DEV-TROIS", "spec": "SPEC-TEXTE"}
	b.Passes = map[string][]store.Pass{
		"spec": {{Number: 1, Content: "SPEC-TEXTE", Current: true}},
		"developpement": {
			{Number: 1, Content: "DEV-UN"}, {Number: 2, Content: "DEV-DEUX"}, {Number: 3, Content: "DEV-TROIS", Current: true},
		},
	}
	p := engine.BuildPrompt(b)
	if !strings.Contains(p, "# Fiche — Spec\n\nSPEC-TEXTE\n") {
		t.Fatal("une partie à passe unique ne doit pas changer :\n", p)
	}
	if strings.Count(p, "# Fiche — Développement") != 1 {
		t.Fatal("un seul titre par partie :\n", p)
	}
	last := -1
	for _, s := range []string{"# Fiche — Développement", "Passe 1 (complète)", "DEV-UN",
		"Passe 2 (changements depuis la passe 1)", "DEV-DEUX", "Passe 3 (changements depuis la passe 2)", "DEV-TROIS"} {
		i := strings.Index(p, s)
		if i <= last {
			t.Fatalf("%q absent ou mal placé :\n%s", s, p)
		}
		last = i
	}
	if strings.Count(p, "DEV-TROIS") != 1 || strings.Contains(p, "à refaire") {
		t.Fatal(p)
	}
	if !strings.Contains(p, "Ce sera la passe 4 de ta partie : ne rends que ce qui change depuis la passe 3, et pourquoi.") {
		t.Fatal("passe à rendre non annoncée :\n", p)
	}
}

func TestBuildPromptPassesToRedo(t *testing.T) {
	t.Parallel()
	b := brief("architecte")
	b.Sections = map[string]string{"spec": "SPEC-TEXTE"}
	b.Passes = map[string][]store.Pass{"architecture": {{Number: 1, Content: "ARCHI-UN"}}}
	p := engine.BuildPrompt(b)
	for _, s := range []string{"# Fiche — Architecture", "à refaire : ces passes ne sont plus à jour", "Passe 1 (complète)", "ARCHI-UN",
		"Ce sera la passe 2 de ta partie : ne rends que ce qui change depuis la passe 1, et pourquoi."} {
		if !strings.Contains(p, s) {
			t.Errorf("%q absent :\n%s", s, p)
		}
	}
}

func TestBuildPromptFirstPassIsNotAnnounced(t *testing.T) {
	t.Parallel()
	b := brief("developpeur")
	b.Passes = map[string][]store.Pass{"spec": {{Number: 1, Content: "SPEC-TEXTE", Current: true}}}
	if p := engine.BuildPrompt(b); strings.Contains(p, "Ce sera la passe") {
		t.Fatal(p)
	}
}

func TestBuildPromptReviewAfterFix(t *testing.T) {
	t.Parallel()
	const command = "git log --cc --reverse abc123..HEAD --not origin/main"
	for _, c := range []struct{ after, check, other string }{
		{"relecteur", "chaque remarque bloquante de la passe de revue précédente", "échec de la recette"},
		{"testeur", "chaque échec de la recette", "remarque bloquante de la passe de revue précédente"},
	} {
		b := brief("relecteur")
		b.ReviewBase, b.ReviewAfter, b.TouchedTests = "abc123", c.after, []string{"total_test.go"}
		p := engine.BuildPrompt(b)
		for _, s := range []string{"# Revue après correction", "abc123", c.check, command, "n'en font pas partie",
			"Ne relis pas tout le diff", "reste du code", "Le verdict porte sur tout le travail", "« retour »", "total_test.go"} {
			if !strings.Contains(p, s) {
				t.Errorf("%s : %q absent :\n%s", c.after, s, p)
			}
		}
		if strings.Contains(p, c.other) || strings.Contains(p, "Rien n'a changé") {
			t.Errorf("%s : texte en trop :\n%s", c.after, p)
		}
		b.ReviewUnchanged = true
		p = engine.BuildPrompt(b)
		if strings.Contains(p, "git log") || !strings.Contains(p, "Rien n'a changé depuis ce commit") ||
			!strings.Contains(p, "rappelle les remarques bloquantes non corrigées") {
			t.Errorf("%s, sans changement :\n%s", c.after, p)
		}
	}
	if p := engine.BuildPrompt(brief("relecteur")); strings.Contains(p, "Revue après correction") {
		t.Fatal(p)
	}
}

func TestBuildPromptStepGroup(t *testing.T) {
	t.Parallel()
	const title = "# Étapes de cette exécution"
	for _, c := range []struct {
		done int
		want []string
		no   []string
	}{
		{0, []string{"Réalise seulement les étapes 1 à 4 sur 12", "Étapes déjà faites : aucune", "étapes 5 à 12", "des étapes 1 à 4"}, nil},
		{4, []string{"Réalise seulement les étapes 5 à 8 sur 12", "Étapes déjà faites : étapes 1 à 4", "« Développement »",
			"étapes 9 à 12", "des étapes 1 à 8", "remplace", "DEV-AVANT"}, nil},
		{8, []string{"Réalise seulement les étapes 9 à 12 sur 12", "Étapes déjà faites : étapes 1 à 8", "des étapes 1 à 12", "DEV-AVANT"},
			[]string{"exécutions suivantes"}},
	} {
		b := brief("developpeur")
		b.Ticket.StepsTotal, b.Ticket.StepsDone = 12, c.done
		if c.done > 0 {
			b.Sections["developpement"] = "DEV-AVANT"
			b.Passes = map[string][]store.Pass{"developpement": {{Number: 1, Content: "DEV-AVANT", Current: true}}}
		}
		p := engine.BuildPrompt(b)
		for _, s := range append(c.want, title) {
			if !strings.Contains(p, s) {
				t.Errorf("%d faites : %q absent :\n%s", c.done, s, p)
			}
		}
		for _, s := range append(c.no, "Ce sera la passe") {
			if strings.Contains(p, s) {
				t.Errorf("%d faites : %q présent :\n%s", c.done, s, p)
			}
		}
	}
}

func TestBuildPromptStepGroupMayStopEarly(t *testing.T) {
	t.Parallel()
	b := brief("developpeur")
	b.Ticket.StepsTotal, b.Ticket.StepsDone = 7, 2
	p := engine.BuildPrompt(b)
	for _, s := range []string{"étapes 3 à 7 sur 7", "arrêtes avant l'étape 7", "de l'étape 1 à la dernière faite"} {
		if !strings.Contains(p, s) {
			t.Errorf("%q absent :\n%s", s, p)
		}
	}
}

func TestBuildPromptWithoutStepGroup(t *testing.T) {
	t.Parallel()
	b := brief("developpeur")
	b.Ticket.StepsTotal = 7
	if got := engine.BuildPrompt(b); got != engine.BuildPrompt(brief("developpeur")) {
		t.Error("7 étapes : la consigne a changé :\n", got)
	}
	r := brief("relecteur")
	r.Ticket.StepsTotal = 12
	if got := engine.BuildPrompt(r); strings.Contains(got, "Étapes de cette exécution") {
		t.Error("consigne du Relecteur :\n", got)
	}
}

func TestBuildPromptRecetteAfterFix(t *testing.T) {
	t.Parallel()
	const title, command = "# Recette après correction", "`git diff abc123..HEAD`"
	b := brief("testeur")
	b.RecetteBase = "abc123"
	p := engine.BuildPrompt(b)
	ordered := []string{title, "Commit vérifié à la passe précédente : abc123.",
		"1. Revérifie d'abord chaque critère en échec à la passe précédente.",
		"2. Regarde ce qui a changé depuis ce commit : " + command, "Revérifie ensuite chaque critère que ces changements peuvent toucher",
		"3. En cas de doute, revérifie le critère.", "chaque critère non revérifié", "Le verdict porte sur tous les critères"}
	last := -1
	for _, s := range ordered {
		i := strings.Index(p, s)
		if i <= last {
			t.Errorf("%q absent ou mal placé :\n%s", s, p)
		}
		last = i
	}
	if strings.Contains(p, "Rien n'a changé") {
		t.Errorf("texte en trop :\n%s", p)
	}
	b.RecetteUnchanged = true
	p = engine.BuildPrompt(b)
	if strings.Contains(p, "git diff") ||
		!strings.Contains(p, "2. Rien n'a changé depuis ce commit : les critères en échec sont quand même à revérifier.") {
		t.Errorf("sans changement :\n%s", p)
	}
	if p := engine.BuildPrompt(brief("testeur")); strings.Contains(p, title) {
		t.Fatal(p)
	}
}

// The Designer's brief carries the frontend-design skill, or says what to tell when it is old or missing.
func TestBuildPromptDesignSkill(t *testing.T) {
	t.Parallel()
	const stale, missing, noStop = "n'était pas à jour", "n'était pas disponible", "ne pose pas de question pour cette raison"
	for _, c := range []struct {
		name         string
		state        skill.State
		text         string
		with, absent []string
	}{
		{"à jour", skill.Current, "# Titre\nSKILL-TEXTE", []string{"\n> # Titre\n> SKILL-TEXTE\n"}, []string{stale, missing}},
		{"ancienne version", skill.Stale, "SKILL-TEXTE", []string{"> SKILL-TEXTE", stale, noStop}, []string{missing}},
		{"indisponible", skill.Missing, "", []string{missing, noStop, "sans lui"}, []string{stale, "\n> "}},
	} {
		b := brief("designer")
		b.QA = nil
		b.Skill, b.SkillState = c.text, c.state
		p := engine.BuildPrompt(b)
		for _, s := range append(c.with, "\n# Skill frontend-design\n") {
			if !strings.Contains(p, s) {
				t.Errorf("%s : %q absent de la consigne", c.name, s)
			}
		}
		for _, s := range c.absent {
			if strings.Contains(p, s) {
				t.Errorf("%s : %q présent dans la consigne", c.name, s)
			}
		}
	}
	for _, agent := range []string{"analyste", "architecte", "developpeur", "relecteur", "testeur", "eclaireur", "auditeur"} {
		b := brief(agent)
		b.Skill, b.SkillState = "SKILL-TEXTE", skill.Current
		if p := engine.BuildPrompt(b); strings.Contains(p, "SKILL-TEXTE") || strings.Contains(p, "frontend-design") {
			t.Errorf("%s reçoit le skill", agent)
		}
	}
}
