package web

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"newton/internal/store"
	"newton/internal/update"
)

// Updates est ce que les pages demandent au pilote de la mise à jour.
type Updates interface {
	Status() (update.Status, error)
	SetAuto(on bool) error
	Request() error
	Force(commit string) error
	Resume()
	Revision() int64
}

type updateStep struct{ Label, Class string }

// majView est la section « Version » des réglages.
type majView struct {
	update.Status
	Disabled   bool   // l'interrupteur est inactif
	Manual     bool   // montrer la commande de mise à jour à la main
	Button     string // libellé du bouton
	ButtonOff  bool
	Running    bool // construction, arrêt ou contrôle
	Steps      []updateStep
	LastAt     string
	LastStage  string
	LastCommit string
	LastFrom   string
	ReadyAt    string // when the launches may be suspended for the ready version, "" when nothing is to say
}

// updateStatus rend l'état de la mise à jour, avec ou sans pilote.
func (s *server) updateStatus() (update.Status, error) {
	st := update.Status{Unavailable: "Démarré sans le lanceur : voir le README."}
	if s.d.Copy {
		st.Unavailable = "Copie isolée de l'audit."
	}
	if s.d.Update != nil {
		st.Newer = s.d.Update()
	}
	if s.d.Updates != nil {
		return s.d.Updates.Status()
	}
	return st, nil
}

func (s *server) controlling() bool { return s.d.Control != nil && s.d.Control() }

func (s *server) majView() (majView, error) {
	st, err := s.updateStatus()
	if err != nil {
		return majView{}, err
	}
	// En contrôle, le pilote ne tourne pas encore : la page le dit elle-même.
	if s.controlling() {
		st.Phase, st.Target, st.Newer = update.PhaseControl, "", ""
		st.Confirm, st.Dropped, st.SuspendFrom = "", false, time.Time{}
	}
	v := majView{Status: st, Disabled: st.Unavailable != "" || s.controlling()}
	v.Manual = st.Unavailable != "" && st.Newer != "" && !s.d.Test && !s.d.Copy
	v.Running = st.Phase == update.PhaseBuilding || st.Phase == update.PhaseStopping || st.Phase == update.PhaseControl
	switch {
	case v.Running:
		v.Button, v.ButtonOff = "Mise à jour en cours", true
	case st.Phase == update.PhaseWaiting || st.Phase == update.PhaseCI:
		v.Button, v.ButtonOff = "Mise à jour demandée", true
	case st.GoalFailed || st.NewerFailed && st.Goal == "":
		v.Button, v.ButtonOff = "Réessayer cette version", st.Unavailable != ""
	default:
		v.Button, v.ButtonOff = "Mettre à jour maintenant", st.Unavailable != "" || st.Newer == ""
	}
	if v.Running {
		// La sauvegarde, le démarrage et la confirmation se jouent hors de la vue de cette version.
		labels := []string{"Construction", "Arrêt", "Sauvegarde", "Démarrage", "Contrôle", "Confirmation"}
		now := slices.Index([]string{update.PhaseBuilding, update.PhaseStopping, "", "", update.PhaseControl}, st.Phase)
		for i, label := range labels {
			class := ""
			switch {
			case i < now:
				class = "done"
			case i == now:
				class = "now"
			}
			v.Steps = append(v.Steps, updateStep{label, class})
		}
	}
	if st.Phase == update.PhaseWaiting && !st.Suspended && !st.SuspendFrom.IsZero() {
		v.ReadyAt = st.SuspendFrom.Local().Format("02/01 à 15:04")
	}
	if st.Last != nil {
		v.LastAt = st.Last.At.Local().Format("02/01 à 15:04")
		v.LastStage = store.StageName(st.Last.Stage)
		v.LastCommit, v.LastFrom = store.ShortSHA(st.Last.Commit), store.ShortSHA(st.Last.From)
	}
	return v, nil
}

// updateAction joue une action de la section « Version » et revient dessus.
func (s *server) updateAction(w http.ResponseWriter, r *http.Request, act func(Updates) error) {
	if s.d.Updates == nil {
		s.renderSettings(w, http.StatusUnprocessableEntity, "Mise à jour indisponible ici.", "")
		return
	}
	if err := act(s.d.Updates); err != nil {
		s.renderSettings(w, http.StatusUnprocessableEntity, err.Error(), "")
		return
	}
	http.Redirect(w, r, "/reglages#version", http.StatusSeeOther)
}

func (s *server) setAutoUpdate(w http.ResponseWriter, r *http.Request) {
	on := r.FormValue("on") == "1"
	s.updateAction(w, r, func(u Updates) error { return u.SetAuto(on) })
}

func (s *server) requestUpdate(w http.ResponseWriter, r *http.Request) {
	s.updateAction(w, r, Updates.Request)
}

// forceUpdate installs a commit despite its CI, after the warning of the settings.
func (s *server) forceUpdate(w http.ResponseWriter, r *http.Request) {
	s.updateAction(w, r, func(u Updates) error { return u.Force(r.FormValue("commit")) })
}

// resumeLaunches lets agents start again while the update stays pending, and goes back where the user was.
func (s *server) resumeLaunches(w http.ResponseWriter, r *http.Request) {
	if s.d.Updates == nil {
		s.renderSettings(w, http.StatusUnprocessableEntity, "Mise à jour indisponible ici.", "")
		return
	}
	s.d.Updates.Resume()
	to := safeReturn(r.FormValue("retour"))
	if to == "" {
		to = "/reglages#version"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// control répond au contrôle de bon fonctionnement fait par le lanceur.
func (s *server) control(w http.ResponseWriter, _ *http.Request) {
	h, err := s.d.Store.Health()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(update.ControlReport{Commit: s.d.Version, Health: h})
}

// holdDuringControl refuse toute action tant que la nouvelle version n'est pas confirmée : un retour arrière
// restaure la base, ce qui y serait écrit maintenant serait perdu.
func (s *server) holdDuringControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.controlling() && r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Mise à jour en cours de contrôle : actions suspendues. Réessaie dans un instant.", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// updating dit si Newton est sur le point de redémarrer.
func updating(st update.Status) bool {
	return st.Phase == update.PhaseBuilding || st.Phase == update.PhaseStopping
}
