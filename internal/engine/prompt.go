package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"newton/internal/store"
	"newton/internal/workflow"
)

// Brief réunit ce qu'un agent doit savoir avant de travailler. La fiche est sa seule mémoire.
type Brief struct {
	Project  store.Project
	Ticket   store.Ticket
	Agent    string
	Sections map[string]string // parties déjà écrites de la fiche
	// Passes holds every pass of each written or erased part, oldest first. A part without any falls back to Sections.
	Passes    map[string][]store.Pass
	QA        []store.Question // questions auxquelles l'utilisateur a déjà répondu
	PiecesDir string           // dossier des pièces jointes du ticket

	UserPieces    []string // noms des pièces jointes par l'utilisateur à la création du ticket
	UserPiecesDir string   // dossier où les lire

	LaunchSheet  string   // Développeur et Testeur : fiche de lancement du projet
	TouchedTests []string // Relecteur : tests existants modifiés ou supprimés par le ticket
	FixBase      string   // Relecteur d'un correctif de CI : commit à partir duquel relire
	FixFiles     []string // Relecteur d'un correctif de CI : fichiers du ticket, seuls à relire

	// Reviewer only, after a return: the commit of the previous pass (empty for a full review), the agent that
	// returned the ticket ("relecteur" or "testeur") and whether nothing changed since that commit.
	ReviewBase      string
	ReviewAfter     string
	ReviewUnchanged bool
}

// parts donne l'ordre des parties de la fiche, avec leur titre.
var parts = []struct{ key, title string }{
	{"spec", "Spec"}, {"design", "Design"}, {"architecture", "Architecture"},
	{"developpement", "Développement"}, {"revue", "Revue"}, {"recette", "Recette"},
}

// passTitle names a pass: only the first one is a complete text.
func passTitle(number int) string {
	if number == 1 {
		return "Passe 1 (complète)"
	}
	return fmt.Sprintf("Passe %d (changements depuis la passe %d)", number, number-1)
}

// writePart writes a part of the sheet, with all its passes in order when there is more than its current text.
func writePart(s *strings.Builder, title, content string, passes []store.Pass) {
	if len(passes) == 0 || len(passes) == 1 && passes[0].Current {
		if content != "" {
			fmt.Fprintf(s, "\n# Fiche — %s\n\n%s\n", title, content)
		}
		return
	}
	fmt.Fprintf(s, "\n# Fiche — %s\n", title)
	if !passes[len(passes)-1].Current {
		s.WriteString("\nPartie à refaire : ces passes ne sont plus à jour.\n")
	}
	for _, p := range passes {
		fmt.Fprintf(s, "\n=== %s ===\n\n%s\n", passTitle(p.Number), p.Content)
	}
}

// feedbackTitle titre le commentaire transmis à l'agent selon son origine.
func feedbackTitle(from string) string {
	switch from {
	case "spec":
		return "Commentaire de l'utilisateur — demande de modification de la spécification, à prendre en compte"
	case "recette":
		return "Commentaire de l'utilisateur — renvoi depuis la recette, à prendre en compte"
	case "ci":
		return "Échec de la CI — journaux des contrôles en échec"
	case "conflit":
		return "Conflit avec la branche principale"
	case "cifiles":
		return "Commentaire de l'utilisateur — fichiers de CI refusés, à prendre en compte"
	case "nocommit":
		return "Commentaire de l'utilisateur — aucun commit n'avait été produit, à prendre en compte"
	}
	return "Commentaire de l'utilisateur, à prendre en compte"
}

// quoteAll met entre guillemets les chemins qui contiennent des espaces.
func quoteAll(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = p
		if strings.ContainsAny(p, " \t'\"") {
			out[i] = strconv.Quote(p)
		}
	}
	return out
}

// writeReviewAfterFix writes the section that limits a review to what changed since the previous pass.
func writeReviewAfterFix(s *strings.Builder, b Brief) {
	check := "chaque remarque bloquante de la passe de revue précédente"
	if b.ReviewAfter == "testeur" {
		check = "chaque échec de la recette"
	}
	s.WriteString("\n# Revue après correction\n\n")
	fmt.Fprintf(s, "Commit relu à la passe précédente : %s.\n\n", b.ReviewBase)
	fmt.Fprintf(s, "1. Vérifie d'abord que %s est corrigé.\n", check)
	if b.ReviewUnchanged {
		s.WriteString("2. Rien n'a changé depuis ce commit : rappelle les remarques bloquantes non corrigées.\n")
	} else {
		fmt.Fprintf(s, "2. Relis ensuite la correction : `git log --cc --reverse %s..HEAD --not origin/%s`. "+
			"Les changements venus de origin/%s n'en font pas partie.\n", b.ReviewBase, b.Project.DefaultBranch, b.Project.DefaultBranch)
	}
	s.WriteString("\nNe relis pas tout le diff du ticket, mais lis le reste du code si la correction le touche. " +
		"Le verdict porte sur tout le travail : une remarque bloquante non corrigée est rappelée et donne « retour ».\n")
}

// BuildPrompt rédige la consigne d'une exécution à partir de la fiche du ticket.
func BuildPrompt(b Brief) string {
	var s strings.Builder
	t := b.Ticket
	fmt.Fprintf(&s, "Projet : %s (branche principale : %s)\n", b.Project.Name, b.Project.DefaultBranch)
	fmt.Fprintf(&s, "Ticket #%d (%s) : %s\n", t.ID, t.Kind, t.Title)
	if t.Branch != "" {
		fmt.Fprintf(&s, "Branche du ticket : %s\n", t.Branch)
	}
	fmt.Fprintf(&s, "\n# Demande de l'utilisateur\n\n%s\n", t.Description)
	if len(b.UserPieces) > 0 {
		fmt.Fprintf(&s, "\n# Pièces jointes par l'utilisateur\n\nFichiers fournis par l'utilisateur avec sa demande ; lis-les, ils font partie de la demande. Ils sont dans %s :\n", b.UserPiecesDir)
		for _, n := range b.UserPieces {
			fmt.Fprintf(&s, "- %s\n", n)
		}
	}
	if t.Capture != "" {
		fmt.Fprintf(&s, "\n# Capture jointe à la demande\n\nCapture d'écran du défaut constaté par l'Auditeur ; lis-la : %s\n",
			filepath.Join(b.PiecesDir, store.CaptureSub, store.CaptureName))
	}
	if len(b.QA) > 0 {
		s.WriteString("\n# Questions déjà posées à l'utilisateur, avec ses réponses\n\n")
		for _, q := range b.QA {
			fmt.Fprintf(&s, "- Question : %s\n  Réponse : %s\n", q.Text, q.Answer)
		}
	}
	for _, p := range parts {
		writePart(&s, p.title, b.Sections[p.key], b.Passes[p.key])
	}
	if t.Feedback != "" {
		fmt.Fprintf(&s, "\n# %s\n\n%s\n", feedbackTitle(t.FeedbackFrom), t.Feedback)
	}
	if b.Agent == "developpeur" || b.Agent == "testeur" {
		if b.LaunchSheet != "" {
			fmt.Fprintf(&s, "\n# Fiche de lancement du projet\n\n%s\n", b.LaunchSheet)
		} else {
			s.WriteString("\nLa fiche de lancement n'est pas encore écrite : trouve comment démarrer et tester le projet.\n")
		}
	}
	if len(b.TouchedTests) > 0 {
		s.WriteString("\n# Tests existants modifiés ou supprimés — justifie chacun par la spec\n\n")
		s.WriteString("Cite chaque chemin ci-dessous dans ta revue avec sa justification. Un cas sans justification est une remarque bloquante.\n\n")
		for _, p := range b.TouchedTests {
			fmt.Fprintf(&s, "- %s\n", p)
		}
	}
	if b.FixBase != "" {
		s.WriteString("\n# Correctif de CI ou de conflit\n\n")
		if len(b.FixFiles) == 0 {
			s.WriteString("Le ticket ne change plus aucun fichier par rapport à la branche principale : il n'y a rien à relire.")
		} else {
			fmt.Fprintf(&s, "Relis seulement le correctif, limité aux fichiers du ticket : `git diff %s..HEAD -- %s`. "+
				"Les changements arrivés par l'intégration de origin/%s n'en font pas partie.", b.FixBase, strings.Join(quoteAll(b.FixFiles), " "), b.Project.DefaultBranch)
		}
		s.WriteString(" La recette n'est pas refaite.\n")
	}
	if b.ReviewBase != "" {
		writeReviewAfterFix(&s, b)
	}
	if t.PortBase != 0 {
		fmt.Fprintf(&s, "\nPorts réservés à ce ticket : %d à %d. N'en utilise pas d'autres.\n", t.PortBase, t.PortBase+9)
	}
	fmt.Fprintf(&s, "\nDossier des pièces du ticket (maquettes, captures) : %s\n", b.PiecesDir)
	part := workflow.PartOf(b.Agent)
	fmt.Fprintf(&s, "Ta partie à rendre : « %s »\n", part)
	if n := len(b.Passes[part]); n > 0 {
		fmt.Fprintf(&s, "Ce sera la passe %d de ta partie : ne rends que ce qui change depuis la passe %d, et pourquoi.\n", n+1, n)
	}
	return s.String()
}

// parseOutcome lit le résultat structuré d'un agent. Sa validité est jugée par workflow.Check.
func parseOutcome(raw json.RawMessage) (workflow.Outcome, error) {
	var o struct {
		Status    string `json:"status"`
		Section   string `json:"section"`
		Question  string `json:"question"`
		TouchesUI bool   `json:"touches_ui"`
		Verdict   string `json:"verdict"`
		Launch    string `json:"launch_sheet"`
		PRTitle   string `json:"pr_title"`
	}
	if len(raw) == 0 || string(raw) == "null" {
		return workflow.Outcome{}, errors.New("aucun résultat structuré")
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return workflow.Outcome{}, errors.New("résultat structuré illisible")
	}
	return workflow.Outcome{Status: o.Status, Section: o.Section, Question: o.Question, TouchesUI: o.TouchesUI, Verdict: o.Verdict, LaunchSheet: o.Launch, PRTitle: o.PRTitle}, nil
}
