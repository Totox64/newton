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
	Key      string // identifie la commande d'une lecture de la page à l'autre : « <ticket>-<Since en ns> »
}

// pointsView est le bloc « Machine » : points, ce qui tourne, la file.
type pointsView struct {
	Used, Free, Capacity, Agents, MaxAgents int
	Over                                    bool
	Cells                                   []string // une classe par case de la jauge : "a", "c", "over" ou ""
	Running                                 []pointsCmd
	Queue                                   []pointsCmd
	Forced                                  []pointsCmd
	Stalled                                 string // durée depuis laquelle la file n'avance plus, "" si elle avance
}

// cmdPoints rend les points des commandes pesées en cours.
func cmdPoints(st engine.SchedState) int {
	n := 0
	for _, c := range st.Running {
		n += c.Weight
	}
	return n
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
		case i < st.Agents:
			v.Cells = append(v.Cells, "a")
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
		m := pointsCmd{Ticket: label(c), TicketID: c.TicketID, Command: c.Command, Weight: c.Weight, Forced: c.Forced, Key: key(c)}
		v.Running = append(v.Running, m)
		if c.Forced {
			v.Forced = append(v.Forced, m)
		}
	}
	for i, c := range st.Queue {
		m := pointsCmd{Ticket: label(c), TicketID: c.TicketID, Command: c.Command, Weight: c.Weight, Next: i == 0, Key: key(c),
			Since: "attend " + duration(now.Sub(c.Since).Milliseconds())}
		if i == 0 {
			m.Why = fmt.Sprintf("Poids %d, %s. Elle passe dès que %s.", c.Weight, plural(st.Free, "point libre", "points libres"), freeNeeded(c.Weight, st.Free))
		} else {
			m.Why = "Derrière la première (ordre strict), même si son poids tiendrait dans les points libres."
		}
		v.Queue = append(v.Queue, m)
	}
	return v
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

// pointsWait dit si les points seuls retiennent un ticket prêt : plus de point libre, ou 5 agents déjà en cours.
func pointsWait(st engine.SchedState) waitView {
	if workflow.AgentSlots(st.Agents, cmdPoints(st)) > 0 {
		return waitView{}
	}
	why := fmt.Sprintf("%d points utilisés sur %d", st.Used, st.Capacity)
	if st.Agents >= workflow.MaxAgents {
		why = fmt.Sprintf("%d agents en cours", st.Agents)
	}
	return waitView{Reason: "points", Class: "points", Icon: "queue", Link: "machine",
		Hint:   "attend des points : " + why,
		Title:  "En attente de points libres",
		Detail: "Ce ticket est prêt, mais " + why + " (" + plural(st.Agents, "agent", "agents") + ", " + plural(len(st.Running), "commande pesée", "commandes pesées") + ") : Newton ne démarre un agent que s'il reste au moins 1 point libre, et jamais plus de 5 agents. Il repartira seul."}
}

// commandWait dit qu'une commande du ticket attend dans la file des points.
func commandWait(st engine.SchedState, ticketID int64, now time.Time) waitView {
	for i, c := range st.Queue {
		if c.TicketID != ticketID || ticketID == 0 {
			continue
		}
		hint := fmt.Sprintf("commande en attente : poids %d, %s", c.Weight, plural(st.Free, "point libre", "points libres"))
		return waitView{Reason: "cmdwait", Class: "cmdwait", Icon: "queue", Link: "machine", Hint: hint,
			Title: "Commande en attente",
			Detail: fmt.Sprintf("L'agent a lancé « %s » (poids %d). Il ne reste que %s sur %d : la commande passera quand %s. Elle est la %s de la file, en attente depuis %s. L'agent ne voit qu'une commande plus longue.",
				c.Command, c.Weight, plural(st.Free, "point libre", "points libres"), st.Capacity, freeNeeded(c.Weight, st.Free), ordinal(i+1), duration(now.Sub(c.Since).Milliseconds()))}
	}
	return waitView{}
}
