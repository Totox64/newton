package workflow

import (
	"slices"

	"newton/internal/store"
)

// stepRank classe les étapes : plus un ticket est proche de la fin, plus il passe tôt.
var stepRank = map[string]int{"recette": 4, "revue": 3, "developpement": 2, "specification": 1, "backlog": 0}

// inProgress dit si un ticket compte dans les tickets en cours de son projet.
// Un ticket pris au Backlog compte dès cet instant : il garde l'étape « backlog » tant que son espace de travail se prépare.
func inProgress(t store.Ticket) bool {
	if t.Archived {
		return false
	}
	return stepRank[t.Step] > 0 || (t.Step == "backlog" && t.State == "running")
}

// isCandidate dit si un ticket attend un agent : à une étape connue, ni archivé ni en pause, à l'état « idle ».
func isCandidate(t store.Ticket) bool {
	_, known := stepRank[t.Step]
	return known && !t.Archived && !t.Paused && t.State == "idle"
}

func inProgressByProject(tickets []store.Ticket) map[int64]int {
	wip := map[int64]int{}
	for _, t := range tickets {
		if inProgress(t) {
			wip[t.ProjectID]++
		}
	}
	return wip
}

// Pending rend les tickets dont une exécution partirait dès qu'une place d'agent se libère : ceux qui attendent un agent
// et que rien d'autre ne retient. Un ticket du Backlog n'en fait pas partie quand son projet a atteint la limite de tickets en cours.
func Pending(tickets []store.Ticket) []store.Ticket {
	wip := inProgressByProject(tickets)
	var out []store.Ticket
	for _, t := range tickets {
		if isCandidate(t) && (t.Step != "backlog" || wip[t.ProjectID] < MaxWIP) {
			out = append(out, t)
		}
	}
	return out
}

// Pick choisit les tickets à lancer maintenant, dans l'ordre.
// lastServed donne, par projet, l'instant de son dernier lancement. running est le nombre d'agents déjà en cours.
func Pick(tickets []store.Ticket, lastServed map[int64]int64, running int) []store.Ticket {
	return PickWhere(tickets, lastServed, AgentSlots(running, store.DefaultMaxAgents), nil)
}

// PickWhere est Pick avec un nombre de places d'agent (voir AgentSlots) et un filtre : un ticket refusé par ok n'est pas candidat, mais compte toujours dans les tickets en cours.
func PickWhere(tickets []store.Ticket, lastServed map[int64]int64, slots int, ok func(store.Ticket) bool) []store.Ticket {
	served := map[int64]int64{}
	var latest int64
	for id, at := range lastServed {
		served[id] = at
		latest = max(latest, at)
	}
	wip := inProgressByProject(tickets)
	var candidates []store.Ticket
	for _, t := range tickets {
		if isCandidate(t) && (ok == nil || ok(t)) {
			candidates = append(candidates, t)
		}
	}

	var picked []store.Ticket
	for len(picked) < slots && len(candidates) > 0 {
		// Retrié à chaque tour : un projet qui vient d'être servi laisse passer les autres.
		slices.SortStableFunc(candidates, func(a, b store.Ticket) int {
			if d := stepRank[b.Step] - stepRank[a.Step]; d != 0 {
				return d
			}
			if a.Kind != b.Kind {
				if a.Kind == "bug" {
					return -1
				}
				return 1
			}
			if d := served[a.ProjectID] - served[b.ProjectID]; d != 0 {
				return sign(d)
			}
			if d := a.Position - b.Position; d != 0 {
				return sign(d)
			}
			return sign(a.ID - b.ID)
		})
		i := slices.IndexFunc(candidates, func(t store.Ticket) bool {
			return t.Step != "backlog" || wip[t.ProjectID] < MaxWIP
		})
		if i < 0 {
			break
		}
		t := candidates[i]
		candidates = slices.Delete(candidates, i, i+1)
		if t.Step == "backlog" {
			wip[t.ProjectID]++
		}
		latest++
		served[t.ProjectID] = latest
		picked = append(picked, t)
	}
	return picked
}

func sign(d int64) int {
	switch {
	case d < 0:
		return -1
	case d > 0:
		return 1
	}
	return 0
}
