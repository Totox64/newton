package workflow_test

import (
	"slices"
	"testing"

	"newton/internal/store"
	"newton/internal/workflow"
)

func cand(id, project int64, kind, step string, pos int64) store.Ticket {
	return store.Ticket{ID: id, ProjectID: project, Kind: kind, Step: step, State: "idle", Position: pos}
}

func ids(ts []store.Ticket) []int64 {
	var out []int64
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return out
}

func TestPickOrder(t *testing.T) {
	all := []store.Ticket{
		cand(1, 1, "feature", "backlog", 1), cand(2, 1, "feature", "revue", 2), cand(3, 1, "bug", "specification", 3),
		cand(4, 1, "feature", "specification", 0), cand(5, 1, "feature", "recette", 9),
	}
	// Plus proche de la fin d'abord ; à étape égale, les bugs ; puis la position.
	if got := ids(workflow.Pick(all, nil, 0)); !slices.Equal(got, []int64{5, 2, 3, 4}) {
		t.Fatal(got)
	}
	if got := ids(workflow.Pick(all[2:4], nil, 0)); !slices.Equal(got, []int64{3, 4}) {
		t.Fatal(got)
	}
	// À étape et type égaux, la position choisie par l'utilisateur décide.
	two := []store.Ticket{cand(1, 1, "feature", "backlog", 5), cand(2, 1, "feature", "backlog", -1)}
	if got := ids(workflow.Pick(two, nil, store.DefaultMaxAgents-1)); !slices.Equal(got, []int64{2}) {
		t.Fatal(got)
	}
}

func TestPickSkipsUnavailable(t *testing.T) {
	paused := cand(1, 1, "bug", "recette", 1)
	paused.Paused = true
	archived := cand(2, 1, "bug", "recette", 1)
	archived.Archived = true
	waiting := cand(3, 1, "bug", "recette", 1)
	waiting.State = "validation"
	integ := cand(4, 1, "bug", "integration", 1)
	ok := cand(5, 1, "feature", "backlog", 1)
	if got := ids(workflow.Pick([]store.Ticket{paused, archived, waiting, integ, ok}, nil, 0)); !slices.Equal(got, []int64{5}) {
		t.Fatal(got)
	}
}

// Review Focus 5 : limites de charge.
func TestPickLimits(t *testing.T) {
	var all []store.Ticket
	for i := int64(1); i <= 6; i++ {
		all = append(all, cand(i, 1, "feature", "backlog", i))
	}
	// Plus de limite fixe à deux agents : seule la limite de tickets en cours du projet borne ici.
	if got := workflow.Pick(all, nil, 0); len(got) != workflow.MaxWIP {
		t.Fatal("limite de tickets en cours :", ids(got))
	}
	if got := workflow.Pick(all, nil, store.DefaultMaxAgents-1); len(got) != 1 {
		t.Fatal(ids(got))
	}
	if got := workflow.Pick(all, nil, store.DefaultMaxAgents); len(got) != 0 {
		t.Fatal(ids(got))
	}
	// Autant de projets que de places : jamais plus d'agents que la limite.
	var spread []store.Ticket
	for i := int64(1); i <= 8; i++ {
		spread = append(spread, cand(i, i, "feature", "backlog", 1))
	}
	if got := workflow.Pick(spread, nil, 0); len(got) != store.DefaultMaxAgents {
		t.Fatal("au plus DefaultMaxAgents agents :", ids(got))
	}
	// 2 tickets déjà en cours dans le projet (dont un en attente de validation) : un seul Backlog peut entrer.
	busy := cand(7, 1, "feature", "developpement", 0)
	busy.State = "running"
	gate := cand(8, 1, "feature", "specification", 0)
	gate.State = "validation"
	if got := ids(workflow.Pick(append(slices.Clone(all), busy, gate), nil, 0)); !slices.Equal(got, []int64{1}) {
		t.Fatal(got)
	}
	// 3 en cours : plus aucun Backlog, mais les tickets en cours avancent toujours.
	third := cand(9, 1, "feature", "revue", 0)
	if got := ids(workflow.Pick(append(slices.Clone(all), busy, gate, third), nil, 0)); !slices.Equal(got, []int64{9}) {
		t.Fatal(got)
	}
	// Un ticket annulé ou resté à l'intégration ne compte pas dans les tickets en cours.
	gone := cand(10, 1, "feature", "developpement", 0)
	gone.Archived = true
	integ := cand(11, 1, "feature", "integration", 0)
	if got := workflow.Pick(append(slices.Clone(all), gone, integ), nil, 0); len(got) != workflow.MaxWIP {
		t.Fatal(ids(got))
	}
	// La limite est par projet : un autre projet garde sa place.
	other := cand(20, 2, "feature", "backlog", 1)
	if got := ids(workflow.Pick(append(slices.Clone(all), busy, gate, third, other), nil, 0)); !slices.Equal(got, []int64{9, 20}) {
		t.Fatal(got)
	}
}

func TestPickRoundRobin(t *testing.T) {
	all := []store.Ticket{cand(1, 1, "feature", "backlog", 1), cand(2, 1, "feature", "backlog", 2), cand(3, 2, "feature", "backlog", 1)}
	// Le projet 1 vient d'être servi : le projet 2 passe devant, à priorité égale.
	if got := ids(workflow.Pick(all, map[int64]int64{1: 100, 2: 50}, store.DefaultMaxAgents-1)); !slices.Equal(got, []int64{3}) {
		t.Fatal(got)
	}
	// Sur un même passage, on alterne.
	if got := ids(workflow.Pick(all, map[int64]int64{1: 50, 2: 50}, store.DefaultMaxAgents-2)); !slices.Equal(got, []int64{1, 3}) {
		t.Fatal(got)
	}
}

// Un ticket pris au Backlog garde l'étape « backlog » pendant que son espace de travail se prépare :
// il compte déjà dans les tickets en cours de son projet.
func TestPickCountsTicketBeingPrepared(t *testing.T) {
	preparing := cand(3, 1, "feature", "backlog", 3)
	preparing.State = "running"
	waiting := func(id int64) store.Ticket {
		x := cand(id, 1, "feature", "specification", id)
		x.State = "validation"
		return x
	}
	all := []store.Ticket{waiting(1), waiting(2), preparing, cand(4, 1, "feature", "backlog", 4)}
	if got := workflow.Pick(all, nil, 1); len(got) != 0 {
		t.Fatal("quatrième ticket mis en cours :", ids(got))
	}
	// Un autre projet n'est pas concerné.
	all = append(all, cand(5, 2, "feature", "backlog", 1))
	if got := workflow.Pick(all, nil, 1); !slices.Equal(ids(got), []int64{5}) {
		t.Fatal(ids(got))
	}
}

// Un ticket refusé par le filtre n'est pas candidat, ne prend pas de place, et laisse sa place à un autre projet.
func TestPickWhereSkipsRefused(t *testing.T) {
	all := []store.Ticket{cand(1, 1, "bug", "recette", 1), cand(2, 1, "bug", "revue", 1), cand(3, 2, "feature", "specification", 1)}
	refuse1 := func(t store.Ticket) bool { return t.ProjectID != 1 }
	if got := ids(workflow.PickWhere(all, nil, store.DefaultMaxAgents, refuse1)); !slices.Equal(got, []int64{3}) {
		t.Fatal(got)
	}
	// Sans filtre : même résultat que Pick.
	if got := ids(workflow.PickWhere(all, nil, store.DefaultMaxAgents, nil)); !slices.Equal(got, ids(workflow.Pick(all, nil, 0))) {
		t.Fatal(got)
	}
}

// Un ticket refusé qui est en développement compte toujours dans le WIP du projet.
func TestPickWhereRefusedStillCountsInWIP(t *testing.T) {
	var all []store.Ticket
	for i := int64(1); i <= workflow.MaxWIP; i++ {
		all = append(all, cand(i, 1, "feature", "specification", i))
	}
	all = append(all, cand(99, 1, "feature", "backlog", 99))
	refuseDev := func(t store.Ticket) bool { return t.Step == "backlog" }
	if got := ids(workflow.PickWhere(all, nil, 0, refuseDev)); len(got) != 0 {
		// seul le backlog est accepté, mais les tickets refusés en spécification remplissent le WIP
		t.Fatal(got)
	}
}

func TestPendingSkipsWhatDoesNotCount(t *testing.T) {
	mk := func(id int64, mod func(*store.Ticket)) store.Ticket {
		x := cand(id, 1, "feature", "developpement", id)
		mod(&x)
		return x
	}
	var all []store.Ticket
	all = append(all, mk(1, func(x *store.Ticket) { x.Paused = true }))
	all = append(all, mk(2, func(x *store.Ticket) { x.Archived = true }))
	for i, st := range []string{"question", "validation", "running", "failed"} {
		st := st
		all = append(all, mk(int64(3+i), func(x *store.Ticket) { x.State = st }))
	}
	if got := workflow.Pending(all); len(got) != 0 {
		t.Fatal(ids(got))
	}
	ok := mk(10, func(*store.Ticket) {})
	if got := ids(workflow.Pending(append(all, ok))); !slices.Equal(got, []int64{10}) {
		t.Fatal(got)
	}
}

func TestPendingBacklogHeldByWIP(t *testing.T) {
	back := cand(1, 1, "feature", "backlog", 1)
	var busy []store.Ticket
	for i := int64(2); i <= int64(1+workflow.MaxWIP); i++ {
		b := cand(i, 1, "feature", "developpement", 0)
		b.State = "running"
		busy = append(busy, b)
	}
	if got := ids(workflow.Pending(append([]store.Ticket{back}, busy...))); len(got) != 0 {
		t.Fatal("retenu par la limite :", got)
	}
	if got := ids(workflow.Pending(append([]store.Ticket{back}, busy[1:]...))); !slices.Equal(got, []int64{1}) {
		t.Fatal(got)
	}
}
