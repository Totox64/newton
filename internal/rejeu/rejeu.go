// Package rejeu applique l'ancienne puis la nouvelle règle de poids aux commandes enregistrées, pour les
// comparer. Il ne fait que lire, et sa sortie ne donne aucun texte de commande.
package rejeu

import (
	"fmt"
	"strings"
	"time"

	"newton/internal/actweight"
	"newton/internal/engine"
	"newton/internal/quota"
	"newton/internal/store"
)

// Counts résume une règle sur les commandes pesées à charge connue. Under-estimated: weight below the real weight
// (see actweight.RealWeight); over-estimated: weight above it.
type Counts struct {
	Learned, Estimated, Start int // par origine du poids
	Under                     int
	UnderHeavy                int // under-estimated with a real weight of 4 or 5
	Over                      int
}

func (c *Counts) add(weight int, origin actweight.Origin, real int) {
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
	}
}

// Threes répartit par origine les poids 3 réellement enregistrés.
type Threes struct{ Total, Start, Learned, Estimated int }

// Result est le résultat d'un rejeu.
type Result struct {
	CPU, Mem, NCPU int // part de machine réglée au moment du rejeu, et cœurs
	MemTotal       uint64
	Commands       int    // commandes pesées à charge connue
	Old, New       Counts // ancienne règle (action exacte ou 3), nouvelle règle
	Threes         Threes
}

// replayed est une mesure préparée pour le rejeu.
type replayed struct {
	store.CommandMeasure
	workdir, norm, family string
	weighs                bool
	hook, end             time.Time // passage au hook, fin de la commande
	real                  int
	known                 bool // charge connue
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
		for i, m := range ms {
			x := replayed{CommandMeasure: m, workdir: engine.WorktreeDir(dataDir, p.Name, m.TicketID), hook: m.StartedAt,
				end: m.StartedAt.Add(time.Duration(m.DurationMS) * time.Millisecond)}
			if m.WaitMS != nil {
				x.hook = m.StartedAt.Add(-time.Duration(*m.WaitMS) * time.Millisecond)
			}
			x.norm, x.weighs = actweight.Normalize(m.Command, x.workdir)
			x.family, _ = actweight.Family(m.Command, x.workdir)
			x.real, x.known = actweight.RealWeight(m, sh)
			all[i] = x
		}
		for i := range all {
			r.replay(all, i, sh)
		}
	}
	return r, nil
}

// replay pèse la commande all[i] avec les deux règles. all est dans l'ordre chronologique des commandes.
func (r *Result) replay(all []replayed, i int, sh actweight.Share) {
	x := all[i]
	three := x.Weight != nil && *x.Weight == actweight.StartWeight
	if !three && !(x.weighs && x.known) {
		return
	}
	// Seules les mesures de la même action ou de la même famille peuvent compter.
	book := actweight.NewBook()
	for j, m := range all {
		if j != i && m.weighs && !m.end.After(x.hook) && (m.norm == x.norm || (x.family != "" && m.family == x.family)) {
			book.AddMeasure(m.CommandMeasure, m.workdir, sh)
		}
	}
	exact := book.Exact(x.Command, x.workdir)
	oldOrigin := actweight.OriginStart
	if len(exact) == 1 && exact[0].Learned() {
		oldOrigin = actweight.OriginLearned
	}
	if three {
		origin := actweight.Origin(x.Origin)
		if origin == "" {
			origin = oldOrigin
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
	if !x.weighs || !x.known {
		return
	}
	r.Commands++
	r.Old.add(actweight.Weigh(exact, x.Command, x.workdir), oldOrigin, x.real)
	weight, origin := book.Weigh(x.Command, x.workdir)
	r.New.add(weight, origin, x.real)
}

// Text rend le résultat en texte.
func (r Result) Text() string {
	var b strings.Builder
	b.WriteString("rejeu des commandes enregistrées : chaque commande n'est pesée qu'avec les mesures finies avant elle\n")
	fmt.Fprintf(&b, "part de machine réglée : CPU %d %% de %d cœurs, RAM %d %% de %s\n", r.CPU, r.NCPU, r.Mem, quota.GB(r.MemTotal))
	fmt.Fprintf(&b, "commandes pesées à charge connue : %d\n", r.Commands)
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
	} {
		fmt.Fprintf(&b, "%-30s %9d %9d\n", l.name, l.old, l.new)
	}
	fmt.Fprintf(&b, "poids 3 enregistrés : %d (départ %d, appris %d, estimé %d)\n", r.Threes.Total, r.Threes.Start, r.Threes.Learned, r.Threes.Estimated)
	return b.String()
}
