package engine_test

import (
	"strings"
	"testing"

	"newton/internal/engine"
)

const earlyTitle = "# Conflit avec la branche principale"

func TestBuildPromptEarlyConflictIsForTheDeveloperOnly(t *testing.T) {
	t.Parallel()
	b := brief("developpeur")
	b.Ticket.HeldAgent = "relecteur"
	b.Ticket.Feedback, b.Ticket.FeedbackFrom = "COMMENTAIRE", "recette"
	p := engine.BuildPrompt(b)
	for _, s := range []string{earlyTitle, "Fusionne origin/main", "pas de rebase", "tests passent", "commite",
		"COMMENTAIRE", "renvoi depuis la recette"} {
		if !strings.Contains(p, s) {
			t.Errorf("%q absent :\n%s", s, p)
		}
	}
	for _, agent := range []string{"relecteur", "testeur"} {
		b := brief(agent)
		plain := engine.BuildPrompt(b)
		b.Ticket.HeldAgent = "testeur"
		if got := engine.BuildPrompt(b); got != plain {
			t.Errorf("%s : consigne changée :\n%s", agent, got)
		}
	}
	if p := engine.BuildPrompt(brief("developpeur")); strings.Contains(p, earlyTitle) {
		t.Error("section présente sans conflit")
	}
}

func TestBuildPromptReviewOfAResolution(t *testing.T) {
	t.Parallel()
	b := brief("relecteur")
	b.ReviewBase, b.ReviewAfter = "abc123", "conflit"
	p := engine.BuildPrompt(b)
	for _, s := range []string{reviewTitle, "Vérifie d'abord que le conflit avec origin/main est résolu.",
		"git log --cc --reverse abc123..HEAD --not origin/main"} {
		if !strings.Contains(p, s) {
			t.Errorf("%q absent :\n%s", s, p)
		}
	}
	b.ReviewUnchanged = true
	p = engine.BuildPrompt(b)
	if !strings.Contains(p, "la résolution n'ajoute rien à relire") || strings.Contains(p, "git log --cc") {
		t.Error(p)
	}
}
