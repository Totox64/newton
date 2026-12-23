package web

import "newton/internal/claudecli"

// ClaudeCLI est ce que les pages demandent au gardien du CLI Claude.
type ClaudeCLI interface {
	Status() claudecli.Status
	// Revision change à chaque nouveau résultat : les pages ouvertes se rafraîchissent.
	Revision() int64
}

// cliView est la section « Claude CLI » des réglages.
type cliView struct {
	Version string // "" : inconnue
	At      string // dernière vérification, "" : la première est en cours
	Err     string // son erreur, "" si elle a réussi
	Off     string // pourquoi Newton ne met pas le CLI à jour ici, "" s'il le fait
}

func (s *server) cliView() cliView {
	switch {
	case s.d.Copy:
		return cliView{Off: "Copie isolée de l'audit : le CLI n'est pas mis à jour ici."}
	case s.d.Test:
		return cliView{Off: "Instance de test : le vrai CLI n'est jamais mis à jour."}
	case s.d.ClaudeCLI == nil:
		return cliView{Off: "Mise à jour indisponible ici."}
	}
	st := s.d.ClaudeCLI.Status()
	v := cliView{Version: st.Version, Err: st.Err}
	if !st.CheckedAt.IsZero() {
		v.At = st.CheckedAt.Local().Format("02/01 à 15:04")
	}
	return v
}
