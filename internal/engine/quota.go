package engine

import (
	"fmt"

	"newton/internal/dockerproxy"
	"newton/internal/quota"
)

// QuotaState est l'état du plafond de ressources pour l'écran des réglages.
type QuotaState struct {
	quota.Status
	// DockerPresent : le Docker réservé répond. DockerCapped : ses conteneurs sont rangés dans le plafond.
	// DockerWhy : pourquoi ils ne le sont pas (vide quand ils le sont ou quand le plafond n'est pas appliqué).
	DockerPresent, DockerCapped bool
	DockerWhy                   string
}

// QuotaStatus rend l'état du plafond.
func (e *Engine) QuotaStatus() QuotaState {
	st := QuotaState{Status: e.d.Quota.Status()}
	if e.d.DockerSock == "" || !dockerproxy.Available(e.d.DockerSock) {
		return st
	}
	st.DockerPresent = true
	if !st.Applied {
		return st
	}
	if why := e.dockerCapProblem(); why != "" {
		st.DockerWhy = why
	} else {
		st.DockerCapped = true
	}
	return st
}

// dockerCapProblem dit pourquoi le démon réservé ne peut pas ranger ses conteneurs dans une slice de l'utilisateur
// (vide s'il le peut) : cela demande le pilote cgroup « systemd » en cgroup v2.
func (e *Engine) dockerCapProblem() string {
	driver, version, err := dockerproxy.Info(e.d.DockerSock)
	switch {
	case err != nil:
		return "le Docker réservé ne dit pas son pilote de cgroup (" + err.Error() + ")"
	case driver != "systemd":
		return fmt.Sprintf("le Docker réservé a le pilote cgroup « %s » au lieu de « systemd »", driver)
	case version != "2":
		return fmt.Sprintf("le Docker réservé est en cgroup v%s au lieu de v2", version)
	}
	return ""
}

// SetShare enregistre la part de machine puis l'applique tout de suite, exécutions en cours comprises.
// Une erreur de systemd n'annule pas l'enregistrement : elle est journalisée et lisible dans QuotaStatus.
func (e *Engine) SetShare(cpu, mem int) error {
	if err := e.d.Store.SetMachineShare(cpu, mem); err != nil {
		return err
	}
	e.logErr("pose du plafond", e.d.Quota.Apply(cpu, mem))
	return nil
}

// SetMaxAgents enregistre le nombre d'agents en même temps et réveille le moteur. Une baisse n'arrête personne.
func (e *Engine) SetMaxAgents(n int) error {
	if err := e.d.Store.SetMaxAgents(n); err != nil {
		return err
	}
	e.Wake()
	return nil
}

// applyShare applique la part enregistrée.
func (e *Engine) applyShare() {
	cpu, mem, err := e.d.Store.MachineShare()
	if err != nil {
		e.logErr("lecture de la part de machine", err)
		return
	}
	e.logErr("pose du plafond", e.d.Quota.Apply(cpu, mem))
}

// startQuota crée la slice d'une exécution. Sans plafond, ou sur une erreur de systemd (journalisée, gardée pour
// les réglages), rend "" : l'exécution part sans plafond.
func (e *Engine) startQuota(runID int64) string {
	slice, err := e.d.Quota.StartRun(runID)
	e.logErr("plafond de l'exécution", err)
	return slice
}

// finishQuota lit les arrêts du plafond mémoire de la slice puis l'arrête, avec tout ce qui reste dedans.
func (e *Engine) finishQuota(slice string) int { return e.d.Quota.FinishRun(slice) }

// memoryKillMessage est l'erreur d'une exécution dont le CLI a été tué par le plafond mémoire.
func (e *Engine) memoryKillMessage() string {
	return fmt.Sprintf("CLI tué : plafond mémoire atteint (%s)", e.memoryShare())
}

// memoryShare writes the share of memory of the agents: « RAM 50 % = 8 Go ».
func (e *Engine) memoryShare() string {
	_, pct, err := e.d.Store.MachineShare()
	e.logErr("lecture de la part de machine", err)
	total := e.d.Quota.Status().MemTotal
	return fmt.Sprintf("RAM %d %% = %s", pct, quota.GB(total/100*uint64(pct)))
}
