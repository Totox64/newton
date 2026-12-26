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
	Protected bool      // waiting for at least ProtectAfter: only higher-priority commands may still pass it
	Prio      bool      // waiting command of a PRIO ticket
	Rest      bool      // running: its shell has ended, these are the points of the processes it left behind
}

// SchedState est l'état de l'ordonnancement par points.
type SchedState struct {
	Capacity  int
	Used      int // peut dépasser Capacity après un passage forcé
	Free      int // jamais en dessous de 0
	Agents    int
	MaxAgents int
	Running   []SchedCmd // commandes pesées en cours, and processes left behind that hold points
	Queue     []SchedCmd // commandes en attente, dans l'ordre de passage
	Over      bool       // les points utilisés dépassent la capacité
	Version   int64      // change à chaque entrée dans la file, passage et fin de commande, avec Stalled et Protected
	// Stalled est la durée depuis laquelle la file n'avance plus : aucune commande pesée n'est passée depuis au moins
	// StallAfter alors que des commandes attendent. 0 si la file n'est pas bloquée.
	Stalled time.Duration
	// Idle lists the running runs reported for waiting without activity.
	Idle []IdleRun
}

// Sched rend l'état des points : en cours, file d'attente, dépassement.
func (e *Engine) Sched() SchedState { return e.measure.snapshot() }

// ProjectActions calcule les actions d'un projet à partir de ses mesures et de la part de machine réglée
// maintenant : les écrans s'en servent, il n'existe qu'ici.
func ProjectActions(st *store.Store, dataDir string, q QuotaState, p store.Project) ([]actweight.Action, error) {
	ms, sh, workdir, err := projectMeasures(st, dataDir, q, p)
	if err != nil {
		return nil, err
	}
	return actweight.Actions(ms, workdir, sh), nil
}

// ProjectBook files the measures of a project by action and by piece: the weight of a command comes from it.
func ProjectBook(st *store.Store, dataDir string, q QuotaState, p store.Project) (*actweight.Book, error) {
	ms, sh, workdir, err := projectMeasures(st, dataDir, q, p)
	if err != nil {
		return nil, err
	}
	book := actweight.NewBook()
	for _, m := range ms {
		book.AddMeasure(m, workdir(m), sh)
	}
	return book, nil
}

// projectMeasures lit les mesures d'un projet, la part de machine réglée maintenant et le dossier de travail de
// chaque mesure.
func projectMeasures(st *store.Store, dataDir string, q QuotaState, p store.Project) ([]store.CommandMeasure, actweight.Share, func(store.CommandMeasure) string, error) {
	var sh actweight.Share
	ms, err := st.MeasuresByProject(p.ID)
	if err != nil {
		return nil, sh, nil, err
	}
	if sh, err = Share(st, q); err != nil {
		return nil, sh, nil, err
	}
	return ms, sh, func(m store.CommandMeasure) string { return WorktreeDir(dataDir, p.Name, m.TicketID) }, nil
}

// Share rend la part de machine réglée maintenant, en octets de RAM et en cœurs.
func Share(st *store.Store, q QuotaState) (actweight.Share, error) {
	cpu, mem, err := st.MachineShare()
	if err != nil {
		return actweight.Share{}, err
	}
	return actweight.Share{RAMBytes: float64(q.MemTotal) * float64(mem) / 100, CPUCores: float64(q.NCPU) * float64(cpu) / 100}, nil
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

// ProtectAfter is the wait after which a command is protected: only higher-priority commands may still pass it.
const ProtectAfter = 10 * time.Minute

// StallAfter est la durée sans passage au bout de laquelle une file non vide est dite bloquée.
const StallAfter = 10 * time.Minute
