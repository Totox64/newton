package engine

import (
	"time"

	"newton/internal/actweight"
	"newton/internal/store"
)

// SchedCmd est une commande pesée vue de l'écran : en cours, ou en attente de points libres.
type SchedCmd struct {
	TicketID  int64 // 0 : exécution de projet
	ProjectID int64
	Agent     string // agent d'une exécution de projet ("" pour un ticket)
	Scout     bool
	Command   string
	Weight    int
	Since     time.Time // début de l'attente (file) ou du passage (en cours)
	Forced    bool      // passée de force à l'approche du délai du hook
}

// SchedState est l'état de l'ordonnancement par points.
type SchedState struct {
	Capacity  int
	Used      int // peut dépasser Capacity après un passage forcé
	Free      int // jamais en dessous de 0
	Agents    int
	MaxAgents int
	Running   []SchedCmd // commandes pesées en cours
	Queue     []SchedCmd // commandes en attente, dans l'ordre de passage
	Over      bool       // les points utilisés dépassent la capacité
	Version   int64      // change à chaque entrée dans la file, passage et fin de commande, et avec Stalled
	// Stalled est la durée depuis laquelle la file n'avance plus : aucune commande pesée n'est passée depuis au moins
	// StallAfter alors que des commandes attendent. 0 si la file n'est pas bloquée.
	Stalled time.Duration
}

// Sched rend l'état des points : en cours, file d'attente, dépassement.
func (e *Engine) Sched() SchedState { return e.measure.snapshot() }

// ProjectActions calcule les actions d'un projet à partir de ses mesures et de la part de machine réglée maintenant.
func (e *Engine) ProjectActions(p store.Project) ([]actweight.Action, error) {
	return ProjectActions(e.d.Store, e.d.DataDir, e.QuotaStatus(), p)
}

// ProjectActions calcule les actions d'un projet : le moteur et les écrans s'en servent, il n'existe qu'ici.
func ProjectActions(st *store.Store, dataDir string, q QuotaState, p store.Project) ([]actweight.Action, error) {
	ms, err := st.MeasuresByProject(p.ID)
	if err != nil {
		return nil, err
	}
	cpu, mem, err := st.MachineShare()
	if err != nil {
		return nil, err
	}
	sh := actweight.Share{RAMBytes: float64(q.MemTotal) * float64(mem) / 100, CPUCores: float64(q.NCPU) * float64(cpu) / 100}
	return actweight.Actions(ms, func(m store.CommandMeasure) string {
		return WorktreeDir(dataDir, p.Name, m.TicketID)
	}, sh), nil
}

// agentCount rend le nombre d'agents en cours : exécutions de tickets (pas l'intégration), Éclaireurs et Auditeur.
func (e *Engine) agentCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := len(e.scouting) + e.auditing
	for _, r := range e.runs {
		if r.agent {
			n++
		}
	}
	return n
}

// forceMargin est l'avance sur le délai du hook à laquelle une commande encore en attente passe de force.
const forceMargin = 5 * time.Minute

// startGrace est le délai entre l'admission d'une commande et son démarrage au-delà duquel ses points sont rendus :
// le CLI peut refuser une commande après la réponse du hook, elle ne démarre alors jamais.
const startGrace = 30 * time.Second

// StallAfter est la durée sans passage au bout de laquelle une file non vide est dite bloquée.
const StallAfter = 10 * time.Minute
