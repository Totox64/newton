package web

import (
	"fmt"
	"time"

	"newton/internal/engine"
	"newton/internal/workflow"
)

// pointsCmd est une commande pesée vue sur la page Projets.
type pointsCmd struct {
	Ticket   string // « boutique #12 », « Éclaireur · boutique » ou « Auditeur · newton »
	TicketID int64  // 0 : Éclaireur
	Command  string
	Weight   int
	Since    string // durée d'attente, pour la file
	Why      string // pourquoi elle attend, pour la file
	Next     bool   // la prochaine à passer
	Forced   bool
	Rest     bool // running: processes left behind by a command whose shell has ended
	// Protected : waiting command that only higher-priority commands may still pass.
	Protected bool
	Prio      bool   // command of a PRIO ticket
	Key       string // identifie la commande d'une lecture de la page à l'autre : « <ticket>-<Since en ns> »
}

// pointsView est le bloc « Machine » : points, ce qui tourne, la file.
type pointsView struct {
	Used, Free, Capacity, Agents, MaxAgents int
	Over                                    bool
	Cells                                   []string // une classe par case de la jauge : "c", "over" ou ""
	Running                                 []pointsCmd
	Queue                                   []pointsCmd
	Forced                                  []pointsCmd
	Stalled                                 string // durée depuis laquelle la file n'avance plus, "" si elle avance
}

func pointsOf(st engine.SchedState, names map[int64]string, now time.Time) pointsView {
	v := pointsView{Used: st.Used, Free: st.Free, Capacity: st.Capacity, Agents: st.Agents, MaxAgents: st.MaxAgents, Over: st.Over}
	if st.Stalled > 0 {
		v.Stalled = duration(st.Stalled.Milliseconds())
	}
	cells := max(st.Capacity, st.Used)
	for i := 0; i < cells; i++ {
		switch {
		case i >= st.Used:
			v.Cells = append(v.Cells, "")
		case st.Over:
			v.Cells = append(v.Cells, "over")
		default:
			v.Cells = append(v.Cells, "c")
		}
	}
	label := func(c engine.SchedCmd) string {
		if c.Scout || c.TicketID == 0 {
			agent := c.Agent
			if agent == "" {
				agent = "eclaireur"
			}
			return agentName(agent) + " · " + names[c.ProjectID]
		}
		return fmt.Sprintf("%s #%d", names[c.ProjectID], c.TicketID)
	}
	key := func(c engine.SchedCmd) string { return fmt.Sprintf("%d-%d", c.TicketID, c.Since.UnixNano()) }
	for _, c := range st.Running {
		m := pointsCmd{Ticket: label(c), TicketID: c.TicketID, Command: c.Command, Weight: c.Weight, Forced: c.Forced, Rest: c.Rest, Key: key(c)}
		v.Running = append(v.Running, m)
		if c.Forced {
			v.Forced = append(v.Forced, m)
		}
	}
	for i, c := range st.Queue {
		m := pointsCmd{Protected: c.Protected, Prio: c.Prio, Ticket: label(c), TicketID: c.TicketID, Command: c.Command, Weight: c.Weight, Next: i == 0, Key: key(c),
			Since: "attend " + duration(now.Sub(c.Since).Milliseconds())}
		if need := c.Weight - st.Free; need > 0 {
			m.Why = "Il manque " + plural(need, "point", "points") + "."
		} else if held := heldBy(st.Queue, i); held > 0 {
			m.Why = fmt.Sprintf("Retenue par la n° %d.", held)
		}
		v.Queue = append(v.Queue, m)
	}
	return v
}

// heldBy returns the rank (from 1) of the command that holds the one at index i of the queue, 0 if none: the first
// command ahead of it that is protected, or that is PRIO when the held one is not.
func heldBy(q []engine.SchedCmd, i int) int {
	for j, c := range q[:i] {
		if c.Protected || (c.Prio && !q[i].Prio) {
			return j + 1
		}
	}
	return 0
}

// freeNeeded dit ce qu'il manque pour qu'une commande passe.
func freeNeeded(weight, free int) string {
	if need := weight - free; need > 0 {
		return plural(need, "point se libère", "points se libèrent")
	}
	return "les commandes qui la précèdent sont passées"
}

func plural(n int, one, many string) string {
	if n > 1 {
		return fmt.Sprintf("%d %s", n, many)
	}
	return fmt.Sprintf("%d %s", n, one)
}

// ordinal écrit un rang : 1re, 2e.
func ordinal(n int) string {
	if n == 1 {
		return "1re"
	}
	return fmt.Sprintf("%de", n)
}

// agentsWait dit si la limite d'agents seule retient un ticket prêt. Les points ne retiennent que les commandes.
func agentsWait(st engine.SchedState) waitView {
	if workflow.AgentSlots(st.Agents, st.MaxAgents) > 0 {
		return waitView{}
	}
	running := plural(st.Agents, "agent", "agents") + " en cours"
	verb := " est en cours"
	if st.Agents > 1 {
		verb = " sont en cours"
	}
	why := fmt.Sprintf("attend un agent libre : %s, limite %d", running, st.MaxAgents)
	return waitView{Reason: "agents", Class: "points", Icon: "queue", Link: "agents", Label: why, Hint: why,
		Title: "En attente d'un agent libre",
		Detail: fmt.Sprintf("Ce ticket est prêt, mais %s%s pour une limite de %d : il démarrera tout seul dès que le nombre d'agents repassera sous la limite.",
			plural(st.Agents, "agent", "agents"), verb, st.MaxAgents)}
}

// idleView is the warning of a sheet whose agent waited without activity; empty Text: none.
type idleView struct{ Text string }

// idleWarning tells whether the running run of the ticket has been reported for waiting without activity.
func idleWarning(st engine.SchedState, ticketID int64) idleView {
	for _, r := range st.Idle {
		if r.TicketID != ticketID || ticketID == 0 {
			continue
		}
		minutes := int(r.For.Minutes())
		if r.Ongoing {
			return idleView{fmt.Sprintf("L'agent attend depuis %d min sans activité. Newton ne l'arrête pas : tu peux le laisser finir ou annuler le ticket.", minutes)}
		}
		return idleView{fmt.Sprintf("L'agent a attendu %d min d'affilée sans activité, puis a repris.", minutes)}
	}
	return idleView{}
}

// commandWait dit qu'une commande du ticket attend dans la file des points.
func commandWait(st engine.SchedState, ticketID int64, now time.Time) waitView {
	for i, c := range st.Queue {
		if c.TicketID != ticketID || ticketID == 0 {
			continue
		}
		hint := fmt.Sprintf("commande en attente : poids %d, %s", c.Weight, plural(st.Free, "point libre", "points libres"))
		since := duration(now.Sub(c.Since).Milliseconds())
		detail := fmt.Sprintf("L'agent a lancé « %s » (poids %d). Il ne reste que %s sur %d : la commande passera quand %s. Elle est la %s de la file, en attente depuis %s. L'agent ne voit qu'une commande plus longue.",
			c.Command, c.Weight, plural(st.Free, "point libre", "points libres"), st.Capacity, freeNeeded(c.Weight, st.Free), ordinal(i+1), since)
		if held := heldBy(st.Queue, i); c.Weight <= st.Free && held > 0 {
			by := fmt.Sprintf("une commande qui attend depuis plus de %d min", int(engine.ProtectAfter.Minutes()))
			if st.Queue[held-1].Prio && !c.Prio {
				by = "la commande d'un ticket PRIO"
			}
			detail = fmt.Sprintf("L'agent a lancé « %s » (poids %d). Retenue par %s. %s de la file, depuis %s.",
				c.Command, c.Weight, by, ordinal(i+1), since)
		}
		return waitView{Reason: "cmdwait", Class: "cmdwait", Icon: "queue", Link: "machine", Hint: hint,
			Title: "Commande en attente", Detail: detail}
	}
	return waitView{}
}
