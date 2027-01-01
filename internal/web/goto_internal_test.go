package web

import (
	"testing"

	"newton/internal/store"
)

func TestGotoPerDecision(t *testing.T) {
	t.Parallel()
	question := &store.Question{Text: "?"}
	for kind, want := range map[string]gotoLink{
		"spec":         {Label: "À toi : valider la spec"},
		"maquette":     {Label: "À toi : valider la maquette"},
		"architecture": {Label: "À toi : valider l'architecture"},
		"question":     {Label: "À toi : répondre à la question"},
		"recette":      {Label: "À toi : valider la recette"},
		"proposition":  {Label: "À toi : valider ou rejeter la proposition", Class: "proposition"},
		"cifiles":      {Label: "À toi : autoriser les changements de CI"},
		"arrete":       {Label: "Ticket arrêté : le relancer", Class: "stop"},
		"nocommit":     {Label: "Ticket arrêté : relancer ou renvoyer", Class: "stop"},
	} {
		got := actionView{Ticket: store.Ticket{ID: 41}, Kind: kind, Questions: []store.Question{*question}}.Goto()
		want.TicketID = 41
		if got == nil || *got != want {
			t.Errorf("%s : %+v, attendu %+v", kind, got, want)
		}
	}
}

func TestGotoWithoutActionBlock(t *testing.T) {
	t.Parallel()
	for _, v := range []actionView{{}, {Kind: "audit-arrete"}, {Kind: "question"}} {
		if got := v.Goto(); got != nil {
			t.Errorf("%q : %+v, attendu aucun lien", v.Kind, got)
		}
	}
}
