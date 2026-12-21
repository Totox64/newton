package workflow

import (
	"slices"

	"newton/internal/actweight"
)

// Cmd est une commande pesée qui attend de passer dans le hook.
type Cmd struct {
	Seq       int64 // ordre d'arrivée
	Weight    int   // 0 : non pesée
	Scout     bool  // commande d'un Éclaireur
	Step      string
	Kind      string
	ProjectID int64
	Position  int64
	TicketID  int64
}

// Used rend les points utilisés : 1 par agent en cours plus les points des commandes en cours.
func Used(agents, cmdPoints int) int { return agents*actweight.AgentWeight + cmdPoints }

// Free rend les points libres, jamais en dessous de 0.
func Free(agents, cmdPoints int) int {
	return max(0, actweight.Capacity-Used(agents, cmdPoints))
}

// AgentSlots rend le nombre d'agents qui peuvent démarrer : au plus MaxAgents en tout, et un point libre chacun.
func AgentSlots(agents, cmdPoints int) int {
	return max(0, min(MaxAgents-agents, Free(agents, cmdPoints)/actweight.AgentWeight))
}

// Order rend la file dans l'ordre de passage : Éclaireurs d'abord, puis l'étape la plus proche de la fin, les bugs
// avant les features, le projet servi le moins récemment, la position dans la colonne, l'ordre d'arrivée.
// served donne, par projet, l'instant de son dernier passage. q n'est pas modifiée.
func Order(q []Cmd, served map[int64]int64) []Cmd {
	out := slices.Clone(q)
	slices.SortStableFunc(out, func(a, b Cmd) int {
		if a.Scout != b.Scout {
			if a.Scout {
				return -1
			}
			return 1
		}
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
		return sign(a.Seq - b.Seq)
	})
	return out
}

// Admit rend les commandes de la file qui passent maintenant, dans l'ordre. Une commande non pesée passe toujours.
// L'ordre est strict : on s'arrête à la première commande pesée qui ne rentre pas dans les points libres.
// Les projets passent à tour de rôle, y compris dans un même lot.
func Admit(q []Cmd, agents, cmdPoints int, served map[int64]int64) []Cmd {
	sv := map[int64]int64{}
	var latest int64
	for id, at := range served {
		sv[id] = at
		latest = max(latest, at)
	}
	var out []Cmd
	rest := slices.Clone(q)
	for len(rest) > 0 {
		rest = Order(rest, sv)
		c := rest[0]
		if c.Weight > 0 {
			if c.Weight > Free(agents, cmdPoints) {
				break
			}
			cmdPoints += c.Weight
			latest++
			sv[c.ProjectID] = latest
		}
		out = append(out, c)
		rest = rest[1:]
	}
	// Les commandes non pesées derrière une commande bloquée passent quand même.
	for _, c := range rest {
		if c.Weight == 0 {
			out = append(out, c)
		}
	}
	return out
}
