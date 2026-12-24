package web_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"newton/internal/store"
	"newton/internal/workflow"
)

// decision is a ticket waiting for one kind of decision.
type decision struct {
	kind, label, form string
	ticket            store.Ticket
}

// decisions prepares one ticket per kind of decision.
func decisions(t *testing.T, s *store.Store) []decision {
	t.Helper()
	p, _ := s.CreateProject("boutique", "u", "main")
	sub, _ := s.CreateSubscription("a", "tok")
	question := waiting(t, s, p.ID, "Question", "developpement", "question", "developpeur")
	r, _ := s.StartRun(question.ID, sub.ID, "developpeur", "sonnet")
	s.AskQuestion(question.ID, r.ID, "Laquelle ?")
	spec := waiting(t, s, p.ID, "Spec", "specification", "validation", "")
	s.PutSection(spec.ID, "spec", "Texte.")
	recette := waiting(t, s, p.ID, "Recette", "recette", "validation", "")
	proposal, err := s.CreateProposal(p.ID, "feature", "Proposition", "d", store.Origin{Audit: "1", Pass: "usage"})
	if err != nil {
		t.Fatal(err)
	}
	cifiles := waiting(t, s, p.ID, "CI", "integration", "cifiles", "")
	stopped := waiting(t, s, p.ID, "Arrêté", "revue", "failed", "relecteur")
	noCommit := waiting(t, s, p.ID, "Sans commit", "integration", "failed", "")
	noCommit, _ = s.UpdateTicket(noCommit.ID, func(x *store.Ticket) { x.Error = workflow.NoCommitPrefix })
	return []decision{
		{"question", "À toi : répondre à la question", "repondre", question},
		{"spec", "À toi : valider la spec", "valider", spec},
		{"recette", "À toi : valider la recette", "valider", recette},
		{"proposition", "À toi : valider ou rejeter la proposition", "valider-proposition", proposal},
		{"cifiles", "À toi : autoriser les changements de CI", "autoriser-ci", cifiles},
		{"arrete", "Ticket arrêté : le relancer", "relancer", stopped},
		{"nocommit", "Ticket arrêté : relancer ou renvoyer", "renvoyer", noCommit},
	}
}

var gotoRe = regexp.MustCompile(`(?s)<a class="goto[^"]*" href="#decision">.*?</a>`)

const anchor = `<div id="decision" tabindex="-1">`

// checkGoto fails unless body has exactly one link and one anchor, with the label and the form of the decision.
func checkGoto(t *testing.T, name, body string, d decision) {
	t.Helper()
	if n, m := strings.Count(body, `class="goto"`)+strings.Count(body, `class="goto `), strings.Count(body, `id="decision"`); n != 1 || m != 1 {
		t.Errorf("%s : %d lien(s), %d ancre(s)", name, n, m)
		return
	}
	link := gotoRe.FindString(body)
	for _, want := range []string{d.label, "· #" + itoa(d.ticket.ID), `<span aria-hidden="true">↓</span>`} {
		if !strings.Contains(link, want) {
			t.Errorf("%s : %q absent du lien %s", name, want, link)
		}
	}
	inOrder(t, body, gotoRe.FindString(body), anchor, `action="/tickets/`+itoa(d.ticket.ID)+`/`+d.form+`"`)
}

func TestGotoOnSheetAndInbox(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	for _, d := range decisions(t, s) {
		sheet := main(t, do(h, "GET", "/tickets/"+itoa(d.ticket.ID), nil).Body.String())
		checkGoto(t, "fiche "+d.kind, sheet, d)
		inbox := main(t, do(h, "GET", "/a-traiter?ticket="+itoa(d.ticket.ID), nil).Body.String())
		checkGoto(t, "à traiter "+d.kind, inbox, d)
		// In the inbox, the link is the first child of the grid, before the list.
		inOrder(t, inbox, `<div class="inbox">`, `class="goto`, `<ul class="inbox-list"`)
	}
}

func TestGotoOnEveryTabAboveThem(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	d := decisions(t, s)[1]
	for _, part := range []string{"", "spec", "design", "architecture", "developpement", "revue", "recette"} {
		b := main(t, do(h, "GET", "/tickets/"+itoa(d.ticket.ID)+"?partie="+part, nil).Body.String())
		checkGoto(t, "onglet "+part, b, d)
		inOrder(t, b, `class="goto`, `<nav class="tabs"`)
	}
}

func TestNoGotoWithoutDecision(t *testing.T) {
	t.Parallel()
	h, s, _, _ := app(t)
	noGoto := func(name, path string) {
		t.Helper()
		b := main(t, do(h, "GET", path, nil).Body.String())
		if strings.Contains(b, `class="goto`) || strings.Contains(b, `id="decision"`) {
			t.Errorf("%s : lien ou ancre en trop :\n%s", name, b)
		}
	}
	noGoto("rien à traiter", "/a-traiter")
	p, _ := s.CreateProject("boutique", "u", "main")
	for name, c := range map[string][2]string{
		"en cours":    {"developpement", "running"},
		"en attente":  {"developpement", "idle"},
		"backlog":     {"backlog", "idle"},
		"intégration": {"integration", "idle"},
		"fusionné":    {"termine", "idle"},
		// A question state whose question is missing shows no action block.
		"question sans texte": {"developpement", "question"},
	} {
		tk := waiting(t, s, p.ID, name, c[0], c[1], "developpeur")
		noGoto(name, "/tickets/"+itoa(tk.ID))
		if c[1] == "question" {
			s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Step, x.State = "termine", "idle" })
		}
	}
	a, _, err := s.CreateAudit(p.ID, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s.ClaimAudit(a.ID)
	if err := s.FailPass(a.ID, "échec", false, time.Now()); err != nil {
		t.Fatal(err)
	}
	noGoto("audit arrêté", "/a-traiter?audit="+itoa(a.ID))
}
