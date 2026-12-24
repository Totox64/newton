package engine

// Activity est ce qui empêche un redémarrage de Newton.
type Activity struct {
	Agents       int // exécutions d'agent, Éclaireurs et passe d'audit compris
	Queued       int // commandes pesées en attente de points
	Integrations int // travaux d'intégration : push, PR, fusion, nettoyage
}

// Calm dit si rien n'est en cours.
func (a Activity) Calm() bool { return a == Activity{} }

// Activity rend ce qui est en cours.
func (e *Engine) Activity() Activity {
	a := Activity{Agents: e.agentCount()}
	e.mu.Lock()
	for _, r := range e.runs {
		if !r.agent {
			a.Integrations++
		}
	}
	e.mu.Unlock()
	e.measure.mu.Lock()
	a.Queued = len(e.measure.queue)
	e.measure.mu.Unlock()
	return a
}

// Freeze bloque tout nouveau lancement si rien n'est en cours, d'un seul geste vis-à-vis de Tick. Sinon il ne
// change rien et rend ce qui est en cours.
func (e *Engine) Freeze() (Activity, bool) {
	e.tick.Lock()
	defer e.tick.Unlock()
	a := e.Activity()
	if a.Calm() {
		e.frozen = true
	}
	return a, a.Calm()
}

// Hold stops (or resumes) new agent launches: tickets, Scouts and audit passes. Unlike Freeze, integrations and
// the runs in progress carry on.
func (e *Engine) Hold(on bool) {
	e.held.Store(on)
	if !on {
		e.Wake()
	}
}

// Thaw rend les lancements possibles après un Freeze resté sans suite.
func (e *Engine) Thaw() {
	e.tick.Lock()
	e.frozen = false
	e.tick.Unlock()
	e.Wake()
}
