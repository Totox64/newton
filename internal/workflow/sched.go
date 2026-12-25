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
	ProjectID int64
	Position  int64
	TicketID  int64
	Protected bool // attend depuis trop longtemps : plus aucune commande pesée classée derrière elle ne la double
	// Prio: command of a PRIO ticket. It comes before all others, and while it does not fit no weighed non PRIO
	// command passes.
	Prio bool
}

// Free rend les points libres, jamais en dessous de 0. Seules les commandes en cours tiennent des points.
func Free(cmdPoints int) int {
	return max(0, actweight.Capacity-cmdPoints)
}

// AgentSlots rend le nombre d'agents qui peuvent démarrer sous la limite réglée, 0 si elle est déjà dépassée.
func AgentSlots(agents, limit int) int {
	return max(0, limit-agents)
}

// Order returns the queue in admission order: PRIO tickets first, then Scouts, the step closest to the end, the least
// recently served project, the position in the column and the arrival order. The ticket kind does not matter.
// served gives, per project, the time it was last served. q is not modified.
func Order(q []Cmd, served map[int64]int64) []Cmd {
	out := slices.Clone(q)
	slices.SortStableFunc(out, func(a, b Cmd) int {
		if a.Prio != b.Prio {
			if a.Prio {
				return -1
			}
			return 1
		}
		if a.Scout != b.Scout {
			if a.Scout {
				return -1
			}
			return 1
		}
		if d := stepRank[b.Step] - stepRank[a.Step]; d != 0 {
			return d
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
// Une commande pesée passe si elle tient dans les points libres, même derrière une commande qui n'y tient pas
// (dépassement), sauf si cette dernière est protégée, ou PRIO quand la commande ne l'est pas. Les projets passent à tour de rôle, y compris dans un même lot :
// la file est retriée après chaque passage.
func Admit(q []Cmd, cmdPoints int, served map[int64]int64) []Cmd {
	sv := map[int64]int64{}
	var latest int64
	for id, at := range served {
		sv[id] = at
		latest = max(latest, at)
	}
	var out []Cmd
	rest := slices.Clone(q)
	for {
		rest = Order(rest, sv)
		i := nextAdmissible(rest, Free(cmdPoints))
		if i < 0 {
			return out
		}
		c := rest[i]
		if c.Weight > 0 {
			cmdPoints += c.Weight
			latest++
			sv[c.ProjectID] = latest
		}
		out = append(out, c)
		rest = slices.Delete(rest, i, i+1)
	}
}

// Unblock returns the command that passes although it does not fit, false if none: when no foreground command holds
// points (foreground is 0), only processes left behind stand in the way, and they never block the queue by themselves.
// It is the first of the queue in admission order. To be applied to what Admit has left in the queue.
func Unblock(q []Cmd, foreground int, served map[int64]int64) (Cmd, bool) {
	if foreground > 0 || len(q) == 0 {
		return Cmd{}, false
	}
	return Order(q, served)[0], true
}

// nextAdmissible rend le rang de la première commande de la file triée qui peut passer, -1 s'il n'y en a pas.
func nextAdmissible(q []Cmd, free int) int {
	held := false     // a protected command that does not fit is ahead: no weighed command passes
	prioHeld := false // a PRIO command that does not fit is ahead: no weighed non PRIO command passes
	for i, c := range q {
		if c.Weight == 0 || (!held && (c.Prio || !prioHeld) && c.Weight <= free) {
			return i
		}
		held = held || c.Protected
		prioHeld = prioHeld || c.Prio
	}
	return -1
}
