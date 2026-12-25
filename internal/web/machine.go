package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"newton/internal/quota"
	"newton/internal/update"
	"newton/internal/workflow"
)

// machineView est la section « Part de machine » des réglages.
type machineView struct {
	CPU, RAM       string // valeurs des champs : le réglage enregistré, ou la saisie refusée
	CPUErr, RAMErr string // refus de chaque champ
	CPUConc        string // « = 4 cœurs sur 8 »
	RAMConc        string // « = 7,8 Go sur 15,5 Go »
	NCPU           int
	TotalGB        string // mémoire totale en Go, point décimal (pour le calcul à la frappe)
	Applied        bool
	Reason         string // pourquoi le plafond n'est pas appliqué
	Fault          string // dernière erreur de systemd
	FaultWhere     string // « L'exécution n° 14 » ou « Le réglage »
	DockerPresent  bool
	DockerCapped   bool
	DockerWhy      string
	Previous       string // « CPU 50 %, RAM 50 % » : rappelé après un refus
}

// num écrit un nombre à la française, sans « ,0 » inutile : 4 → « 4 », 2.4 → « 2,4 ».
func num(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	s = strings.TrimSuffix(s, ".0")
	return strings.Replace(s, ".", ",", 1)
}

func coresText(pct, ncpu int) string {
	v := float64(pct*ncpu) / 100
	unit := "cœurs"
	if v <= 1 {
		unit = "cœur"
	}
	return num(v) + " " + unit
}

func gbText(pct int, total uint64) string { return quota.GB(total / 100 * uint64(pct)) }

// machine prépare la section ; cpu et ram sont les valeurs à mettre dans les champs.
func (s *server) machine(cpu, ram string) (machineView, error) {
	scpu, smem, err := s.d.Store.MachineShare()
	if err != nil {
		return machineView{}, err
	}
	st := s.d.Engine.QuotaStatus()
	m := machineView{CPU: cpu, RAM: ram, NCPU: st.NCPU, Applied: st.Applied, Reason: st.Reason,
		DockerPresent: st.DockerPresent, DockerCapped: st.DockerCapped, DockerWhy: st.DockerWhy,
		Previous: fmt.Sprintf("CPU %d %%, RAM %d %%", scpu, smem)}
	if m.CPU == "" {
		m.CPU = strconv.Itoa(scpu)
	}
	if m.RAM == "" {
		m.RAM = strconv.Itoa(smem)
	}
	if st.MemTotal > 0 {
		m.TotalGB = strconv.FormatFloat(float64(st.MemTotal)/(1<<30), 'f', 2, 64)
	}
	// Les valeurs concrètes sont celles du réglage enregistré, ou de la saisie si elle est valide.
	cpuPct, ramPct := scpu, smem
	if v, err := quota.ValidShare(m.CPU); err == nil {
		cpuPct = v
	}
	if v, err := quota.ValidShare(m.RAM); err == nil {
		ramPct = v
	}
	m.CPUConc = "= " + coresText(cpuPct, st.NCPU) + " sur " + strconv.Itoa(st.NCPU)
	if st.MemTotal > 0 {
		m.RAMConc = "= " + gbText(ramPct, st.MemTotal) + " sur " + quota.GB(st.MemTotal)
	}
	if st.LastErr != "" {
		m.Fault = st.LastErr
		m.FaultWhere = "Le réglage"
		if st.LastErrRun > 0 {
			m.FaultWhere = fmt.Sprintf("L'exécution n° %d", st.LastErrRun)
		}
	}
	return m, nil
}

// setMachineShare enregistre la part de machine et l'applique tout de suite.
func (s *server) setMachineShare(w http.ResponseWriter, r *http.Request) {
	rawCPU, rawRAM := strings.TrimSpace(r.FormValue("cpu")), strings.TrimSpace(r.FormValue("ram"))
	form := settingsData{}
	m, err := s.machine(rawCPU, rawRAM)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cpu, cpuErr := quota.ValidShare(rawCPU)
	ram, ramErr := quota.ValidShare(rawRAM)
	if cpuErr != nil || ramErr != nil {
		var msgs []string
		if cpuErr != nil {
			m.CPUErr = cpuErr.Error()
			msgs = append(msgs, "Part de CPU refusée : "+cpuErr.Error()+".")
		}
		if ramErr != nil {
			m.RAMErr = ramErr.Error()
			msgs = append(msgs, "Part de RAM refusée : "+ramErr.Error()+".")
		}
		form.Machine = &m
		s.renderSettingsWith(w, http.StatusUnprocessableEntity, strings.Join(msgs, " ")+" Le réglage précédent ("+m.Previous+") reste en place.", "", form)
		return
	}
	if err := s.d.Engine.SetShare(cpu, ram); err != nil {
		form.Machine = &m
		s.renderSettingsWith(w, http.StatusUnprocessableEntity, "Enregistrement impossible : "+err.Error()+". Le réglage précédent ("+m.Previous+") reste en place.", "", form)
		return
	}
	st := s.d.Engine.QuotaStatus()
	notice := fmt.Sprintf("Enregistré : CPU %d %% (%s), RAM %d %% (%s).", cpu, coresText(cpu, st.NCPU), ram, gbText(ram, st.MemTotal))
	if st.Applied {
		notice += " Appliqué tout de suite, y compris aux exécutions en cours."
	} else {
		notice += " Le plafond n'est pas appliqué sur cette machine (" + st.Reason + ") : le réglage s'appliquera dès qu'elle le permettra."
	}
	s.renderSettings(w, http.StatusOK, "", notice)
}

// agentsView est la section « Agents en même temps » des réglages.
type agentsView struct {
	Value    string // valeur du champ : le réglage enregistré, ou la saisie refusée
	Err      string // refus de la saisie
	Previous int    // réglage enregistré, rappelé après un refus
	Min, Max int
}

func (s *server) agents() (agentsView, error) {
	n, err := s.d.Store.MaxAgents()
	if err != nil {
		return agentsView{}, err
	}
	return agentsView{Value: strconv.Itoa(n), Previous: n, Min: workflow.MinAgentLimit, Max: workflow.MaxAgentLimit}, nil
}

// setMaxAgents enregistre le nombre d'agents en même temps.
func (s *server) setMaxAgents(w http.ResponseWriter, r *http.Request) {
	a, err := s.agents()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	raw := strings.TrimSpace(r.FormValue("agents"))
	refuse := func(msg string) {
		a.Value = raw
		s.renderSettingsWith(w, http.StatusUnprocessableEntity, fmt.Sprintf("%s Le réglage précédent (%d) reste en place.", msg, a.Previous), "", settingsData{Agents: &a})
	}
	n, err := workflow.ValidAgentLimit(raw)
	if err != nil {
		a.Err = err.Error()
		refuse("Nombre d'agents refusé : " + a.Err + ".")
		return
	}
	if err := s.d.Engine.SetMaxAgents(n); err != nil {
		refuse("Enregistrement impossible : " + err.Error() + ".")
		return
	}
	s.renderSettings(w, http.StatusOK, "", "Enregistré : "+plural(n, "agent", "agents")+" en même temps. Appliqué tout de suite.")
}

// delayView is the « Suspension des lancements » setting of the « Version » section.
type delayView struct {
	Value    string // field value: the stored setting, or the refused input
	Err      string // why the input was refused
	Previous int    // stored setting, recalled after a refusal
	Min, Max int
}

func (s *server) suspendDelay() (delayView, error) {
	n, err := s.d.Store.SuspendDelay()
	if err != nil {
		return delayView{}, err
	}
	return delayView{Value: strconv.Itoa(n), Previous: n, Min: update.MinSuspendDelay, Max: update.MaxSuspendDelay}, nil
}

// setSuspendDelay stores the delay between two suspensions; the pilot reads it at its next pass.
func (s *server) setSuspendDelay(w http.ResponseWriter, r *http.Request) {
	d, err := s.suspendDelay()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	raw := strings.TrimSpace(r.FormValue("delai"))
	refuse := func(msg string) {
		d.Value = raw
		s.renderSettingsWith(w, http.StatusUnprocessableEntity, fmt.Sprintf("%s Le réglage précédent (%d) reste en place.", msg, d.Previous), "", settingsData{Delay: &d})
	}
	n, err := update.ValidSuspendDelay(raw)
	if err != nil {
		d.Err = err.Error()
		refuse(d.Err)
		return
	}
	if err := s.d.Store.SetSuspendDelay(n); err != nil {
		refuse("Enregistrement impossible : " + err.Error() + ".")
		return
	}
	set := "pas de délai"
	if n > 0 {
		set = plural(n, "heure", "heures")
	}
	s.renderSettings(w, http.StatusOK, "", "Enregistré : "+set+" entre deux suspensions.")
}
