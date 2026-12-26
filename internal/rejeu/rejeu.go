// Package rejeu applies the previous and the current weighing rule to the recorded commands, to compare them.
// It only reads, and its output gives no command text.
package rejeu

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"newton/internal/actweight"
	"newton/internal/engine"
	"newton/internal/quota"
	"newton/internal/store"
)

// Counts sums up a rule over the commands with a known load that both rules weigh. Under: weight below the real
// weight of the measure (see actweight.RealWeight); Right: equal to it; Over: weight above it.
type Counts struct {
	Learned, Estimated, Start int // par origine du poids
	Right                     int
	Under                     int
	UnderHeavy                int // under-estimated with a real weight of 4 or 5
	Over                      int
	ShortHigh                 int // duration and CPU time under 1 s, weight of 3 or more
}

func (c *Counts) add(weight int, origin actweight.Origin, real int, short bool) {
	if short && weight >= actweight.StartWeight {
		c.ShortHigh++
	}
	switch origin {
	case actweight.OriginLearned:
		c.Learned++
	case actweight.OriginEstimated:
		c.Estimated++
	default:
		c.Start++
	}
	switch {
	case weight < real:
		c.Under++
		if real >= 4 {
			c.UnderHeavy++
		}
	case weight > real:
		c.Over++
	default:
		c.Right++
	}
}

// Threes répartit par origine les poids 3 réellement enregistrés.
type Threes struct{ Total, Start, Learned, Estimated int }

// Result est le résultat d'un rejeu.
type Result struct {
	CPU, Mem, NCPU int // part de machine réglée au moment du rejeu, et cœurs
	MemTotal       uint64
	Commands       int    // commandes pesées par les deux règles, à charge connue
	Old, New       Counts // previous rule (actweight.NewOldBook), current rule (actweight.NewBook)
	Threes         Threes
}

// replayed est une mesure préparée pour le rejeu.
type replayed struct {
	store.CommandMeasure
	workdir   string
	hook, end time.Time // passage au hook, fin de la commande
}

// Events of a replay, in the order they happen at the same instant.
const (
	eventEnd     = iota // a measure becomes known
	eventHook           // a command is weighed
	eventLateEnd        // end of a command which ends no later than its own hook: it must not see itself
)

type event struct {
	at      time.Time
	kind, i int
}

// Run rejoue les commandes de tous les projets. dataDir est le dossier de données de l'instance qui les a
// enregistrées. Chaque commande n'est pesée qu'avec les mesures terminées avant son passage au hook.
func Run(st *store.Store, dataDir string, nCPU int, memTotal uint64) (Result, error) {
	r := Result{NCPU: nCPU, MemTotal: memTotal}
	var err error
	if r.CPU, r.Mem, err = st.MachineShare(); err != nil {
		return r, err
	}
	sh, err := engine.Share(st, engine.QuotaState{Status: quota.Status{NCPU: nCPU, MemTotal: memTotal}})
	if err != nil {
		return r, err
	}
	projects, err := st.Projects()
	if err != nil {
		return r, err
	}
	for _, p := range projects {
		ms, err := st.MeasuresByProject(p.ID)
		if err != nil {
			return r, err
		}
		all := make([]replayed, len(ms))
		events := make([]event, 0, 2*len(ms))
		for i, m := range ms {
			x := replayed{CommandMeasure: m, workdir: engine.WorktreeDir(dataDir, p.Name, m.TicketID), hook: m.StartedAt,
				end: m.StartedAt.Add(time.Duration(m.DurationMS) * time.Millisecond)}
			if m.WaitMS != nil {
				x.hook = m.StartedAt.Add(-time.Duration(*m.WaitMS) * time.Millisecond)
			}
			all[i] = x
			end := event{x.end, eventEnd, i}
			if !x.end.After(x.hook) {
				end.kind = eventLateEnd
			}
			events = append(events, event{x.hook, eventHook, i}, end)
		}
		slices.SortFunc(events, func(a, b event) int {
			return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.kind, b.kind), cmp.Compare(a.i, b.i))
		})
		oldBook, book := actweight.NewOldBook(), actweight.NewBook()
		for _, e := range events {
			x := all[e.i]
			if e.kind == eventHook {
				r.weigh(x, oldBook, book, sh)
				continue
			}
			oldBook.AddMeasure(x.CommandMeasure, x.workdir, sh)
			book.AddMeasure(x.CommandMeasure, x.workdir, sh)
		}
	}
	return r, nil
}

// weigh pèse la commande x avec les deux règles, d'après les mesures que leurs livres ont déjà.
func (r *Result) weigh(x replayed, oldBook, book *actweight.Book, sh actweight.Share) {
	if x.Weight != nil && *x.Weight == actweight.StartWeight {
		origin := actweight.Origin(x.Origin)
		if origin == "" {
			// Recorded before estimation existed: learned from the same action, or start.
			origin = actweight.OriginStart
			if exact := oldBook.Exact(x.Command, x.workdir); len(exact) == 1 && exact[0].Learned() {
				origin = actweight.OriginLearned
			}
		}
		r.Threes.Total++
		switch origin {
		case actweight.OriginLearned:
			r.Threes.Learned++
		case actweight.OriginEstimated:
			r.Threes.Estimated++
		default:
			r.Threes.Start++
		}
	}
	// Both rules are judged against the same real weight.
	real, known := actweight.RealWeight(x.CommandMeasure, sh)
	if !known {
		return
	}
	weight, origin := book.Weigh(x.Command, x.workdir)
	oldWeight, oldOrigin := oldBook.Weigh(x.Command, x.workdir)
	if origin == actweight.OriginNone || oldOrigin == actweight.OriginNone {
		return
	}
	short := x.DurationMS < actweight.ShortMS && *x.CPUMS < actweight.ShortMS
	r.Commands++
	r.Old.add(oldWeight, oldOrigin, real, short)
	r.New.add(weight, origin, real, short)
}

// Text rend le résultat en texte.
func (r Result) Text() string {
	var b strings.Builder
	b.WriteString("rejeu des commandes enregistrées : chaque commande n'est pesée qu'avec les mesures finies avant elle\n")
	fmt.Fprintf(&b, "part de machine réglée : CPU %d %% de %d cœurs, RAM %d %% de %s\n", r.CPU, r.NCPU, r.Mem, quota.GB(r.MemTotal))
	fmt.Fprintf(&b, "commandes pesées à charge connue : %d\n", r.Commands)
	b.WriteString("les deux colonnes sont jugées avec la même charge réelle (RAM seule sous 1 s)\n")
	fmt.Fprintf(&b, "%-30s %9s %9s\n", "", "ancienne", "nouvelle")
	for _, l := range []struct {
		name     string
		old, new int
	}{
		{"poids appris", r.Old.Learned, r.New.Learned},
		{"poids estimé", r.Old.Estimated, r.New.Estimated},
		{"poids de départ", r.Old.Start, r.New.Start},
		{"sous-estimées", r.Old.Under, r.New.Under},
		{"  dont tranche réelle 4 ou 5", r.Old.UnderHeavy, r.New.UnderHeavy},
		{"surestimées", r.Old.Over, r.New.Over},
		{"moins de 1 s à 3 ou plus", r.Old.ShortHigh, r.New.ShortHigh},
	} {
		fmt.Fprintf(&b, "%-30s %9d %9d\n", l.name, l.old, l.new)
	}
	percent := func(n int) int { return (100*n + r.Commands/2) / max(r.Commands, 1) }
	fmt.Fprintf(&b, "commandes justes : ancienne %d (%d %%), nouvelle %d (%d %%)\n",
		r.Old.Right, percent(r.Old.Right), r.New.Right, percent(r.New.Right))
	fmt.Fprintf(&b, "poids 3 enregistrés : %d (départ %d, appris %d, estimé %d)\n", r.Threes.Total, r.Threes.Start, r.Threes.Learned, r.Threes.Estimated)
	return b.String()
}
