package web

import (
	"encoding/json"
	"net/http"

	"newton/internal/update"
)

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
		if s.d.Control != nil && s.d.Control() && r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Mise à jour en cours de contrôle : actions suspendues. Réessaie dans un instant.", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}
