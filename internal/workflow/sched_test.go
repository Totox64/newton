package workflow_test

import (
	"slices"
	"testing"

	"newton/internal/workflow"
)

func seqs(cs []workflow.Cmd) []int64 {
	var out []int64
	for _, c := range cs {
		out = append(out, c.Seq)
	}
	return out
}

func TestAgentSlots(t *testing.T) {
	cases := []struct{ agents, limit, want int }{
		{0, 5, 5}, {5, 5, 0}, {7, 3, 0}, {2, 8, 6}, {4, 5, 1}, {0, 1, 1},
	}
	for _, c := range cases {
		if got := workflow.AgentSlots(c.agents, c.limit); got != c.want {
			t.Errorf("AgentSlots(%d, %d) = %d, attendu %d", c.agents, c.limit, got, c.want)
		}
	}
	if workflow.Free(8) != 2 || workflow.Free(0) != 10 || workflow.Free(12) != 0 {
		t.Error("Free")
	}
}

func TestAdmitUnweighedAlwaysPasses(t *testing.T) {
	q := []workflow.Cmd{{Seq: 1, Weight: 5, Step: "recette"}, {Seq: 2, Weight: 0, Step: "specification"}}
	got := workflow.Admit(q, 10, nil)
	if !slices.Equal(seqs(got), []int64{2}) {
		t.Errorf("%v", seqs(got))
	}
}

// Deux commandes de poids 5 passent ensemble, pas une troisième.
func TestAdmitTwoHeaviestTogether(t *testing.T) {
	q := []workflow.Cmd{{Seq: 1, Weight: 5, Step: "recette"}, {Seq: 2, Weight: 5, Step: "recette"}, {Seq: 3, Weight: 5, Step: "recette"}}
	if got := workflow.Admit(q, 0, nil); !slices.Equal(seqs(got), []int64{1, 2}) {
		t.Errorf("%v", seqs(got))
	}
}

// Une petite commande double une grosse qui ne tient pas, tant que celle-ci n'est pas protégée.
func TestAdmitSmallOvertakesUnprotected(t *testing.T) {
	q := []workflow.Cmd{{Seq: 1, Weight: 2, Step: "specification"}, {Seq: 2, Weight: 5, Step: "recette"}}
	if got := workflow.Admit(q, 7, nil); !slices.Equal(seqs(got), []int64{1}) {
		t.Errorf("%v", seqs(got))
	}
}

// La mieux classée de celles qui tiennent passe d'abord, puis le parcours continue avec les points restants.
func TestAdmitBestFittingFirst(t *testing.T) {
	q := []workflow.Cmd{
		{Seq: 1, Weight: 1, Step: "specification"}, {Seq: 2, Weight: 2, Step: "developpement"},
		{Seq: 3, Weight: 3, Step: "revue"}, {Seq: 4, Weight: 5, Step: "recette"},
	}
	got := workflow.Admit(q, 6, nil) // 4 libres : le 5 ne tient pas, 3 puis 1 passent, pas le 2
	if !slices.Equal(seqs(got), []int64{3, 1}) {
		t.Errorf("%v", seqs(got))
	}
}

func TestAdmitProtectedHeadBlocksWeighted(t *testing.T) {
	q := []workflow.Cmd{
		{Seq: 1, Weight: 5, Step: "recette", Protected: true},
		{Seq: 2, Weight: 1, Step: "specification"},
		{Seq: 3, Weight: 0, Step: "specification"},
	}
	if got := workflow.Admit(q, 7, nil); !slices.Equal(seqs(got), []int64{3}) {
		t.Errorf("%v", seqs(got))
	}
}

// Une protégée en 3ᵉ position retient celles de derrière, pas celles de devant, même arrivées après elle.
func TestAdmitProtectedInThirdPosition(t *testing.T) {
	q := []workflow.Cmd{
		{Seq: 1, Weight: 5, Step: "revue", Protected: true},
		{Seq: 2, Weight: 1, Step: "specification"},
		{Seq: 3, Weight: 4, Step: "recette"},
		{Seq: 4, Weight: 2, Scout: true},
	}
	got := workflow.Admit(q, 7, nil) // 3 libres : l'Éclaireur (2) passe, le 4 attend, la protégée retient le 1
	if !slices.Equal(seqs(got), []int64{4}) {
		t.Errorf("%v", seqs(got))
	}
}

func TestAdmitProtectedPassesWhenItFits(t *testing.T) {
	q := []workflow.Cmd{
		{Seq: 1, Weight: 1, Step: "specification"},
		{Seq: 2, Weight: 3, Step: "developpement", Protected: true},
	}
	if got := workflow.Admit(q, 7, nil); !slices.Equal(seqs(got), []int64{2}) {
		t.Errorf("%v", seqs(got))
	}
	// Une autre protégée qui ne tient pas est devant : elle retient la suivante.
	q = append(q, workflow.Cmd{Seq: 3, Weight: 5, Step: "recette", Protected: true})
	if got := workflow.Admit(q, 7, nil); len(got) != 0 {
		t.Errorf("%v", seqs(got))
	}
}

// Un dépassement est un passage : le projet qui en profite passe ensuite après les autres.
func TestAdmitOvertakingCountsForRoundRobin(t *testing.T) {
	q := []workflow.Cmd{
		{Seq: 1, Weight: 5, Step: "recette", ProjectID: 3},
		{Seq: 2, Weight: 1, Step: "revue", ProjectID: 1}, {Seq: 3, Weight: 1, Step: "revue", ProjectID: 1},
		{Seq: 4, Weight: 1, Step: "revue", ProjectID: 2},
	}
	got := workflow.Admit(q, 7, map[int64]int64{1: 1, 2: 2})
	if !slices.Equal(seqs(got), []int64{2, 4, 3}) {
		t.Errorf("%v", seqs(got))
	}
}

// Une commande d'arrière-plan passe sans consommer de points : la mieux classée qui tenait passe avant la petite.
func TestAdmitBackgroundHoldsNoPoints(t *testing.T) {
	q := []workflow.Cmd{
		{Seq: 1, Weight: 3, Step: "recette", Background: true},
		{Seq: 2, Weight: 8, Step: "recette"}, {Seq: 3, Weight: 2, Step: "recette"},
	}
	if got := workflow.Admit(q, 0, nil); !slices.Equal(seqs(got), []int64{1, 2, 3}) {
		t.Errorf("%v", seqs(got))
	}
}

func TestOrder(t *testing.T) {
	q := []workflow.Cmd{
		{Seq: 1, Weight: 1, Step: "recette", Kind: "feature", ProjectID: 1, Position: 1, TicketID: 1},
		{Seq: 2, Weight: 1, Step: "specification", Kind: "feature", ProjectID: 1, Position: 1, TicketID: 2},
		{Seq: 3, Weight: 1, Step: "recette", Kind: "bug", ProjectID: 1, Position: 5, TicketID: 3},
		{Seq: 4, Weight: 1, Step: "recette", Kind: "feature", ProjectID: 2, Position: 1, TicketID: 4},
		{Seq: 5, Weight: 1, Step: "recette", Kind: "feature", ProjectID: 1, Position: 0, TicketID: 5},
		{Seq: 6, Weight: 1, Step: "recette", Kind: "feature", ProjectID: 1, Position: 1, TicketID: 1},
		{Seq: 7, Weight: 1, Scout: true, ProjectID: 1},
	}
	// Éclaireur, bug, puis à étape et type égaux le projet servi le moins récemment (2), puis position, puis arrivée.
	got := workflow.Order(q, map[int64]int64{1: 10, 2: 5})
	if !slices.Equal(seqs(got), []int64{7, 3, 4, 5, 1, 6, 2}) {
		t.Errorf("%v", seqs(got))
	}
	// L'entrée n'est pas modifiée.
	if q[0].Seq != 1 || q[6].Seq != 7 {
		t.Error("entrée modifiée")
	}
}

func TestAdmitRoundRobinInBatch(t *testing.T) {
	q := []workflow.Cmd{
		{Seq: 1, Weight: 1, Step: "recette", ProjectID: 1}, {Seq: 2, Weight: 1, Step: "recette", ProjectID: 1},
		{Seq: 3, Weight: 1, Step: "recette", ProjectID: 2},
	}
	got := workflow.Admit(q, 0, map[int64]int64{1: 1, 2: 2})
	if !slices.Equal(seqs(got), []int64{1, 3, 2}) {
		t.Errorf("%v", seqs(got))
	}
}

func TestAdmitOverCapacity(t *testing.T) {
	q := []workflow.Cmd{{Seq: 1, Weight: 1, Step: "recette"}}
	if got := workflow.Admit(q, 11, nil); len(got) != 0 { // 11 points utilisés
		t.Errorf("%v", seqs(got))
	}
}

func TestValidAgentLimit(t *testing.T) {
	for in, want := range map[string]int{"1": 1, "5": 5, "20": 20, " 8 ": 8} {
		if got, err := workflow.ValidAgentLimit(in); err != nil || got != want {
			t.Errorf("ValidAgentLimit(%q) = %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0", "21", "-1", "2.5", "2,5", "abc"} {
		if _, err := workflow.ValidAgentLimit(in); err == nil || err.Error() != "un nombre entier de 1 à 20 est attendu" {
			t.Errorf("ValidAgentLimit(%q) : %v", in, err)
		}
	}
}
