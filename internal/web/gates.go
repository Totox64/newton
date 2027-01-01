package web

import (
	"newton/internal/store"
	"newton/internal/workflow"
)

// gate is what one of the stops of the specification shows.
type gate struct {
	Title, Intro, Button, Help string

	Part  string          // part proper to the stop: the sheet opens on it and a change request preselects it
	Reads map[string]bool // parts of the sheet the inbox shows
	Open  map[string]bool // those it shows unfolded
}

// gates holds the three stops of the specification, by pending kind: "maquette" after the Designer, "architecture"
// after the Architect on a ticket with a design, "spec" after the Architect on the others.
var gates = map[string]gate{
	"maquette": {
		Title:  "À toi : la spec et la maquette sont prêtes",
		Intro:  "Tu les valides ensemble. L'Architecte écrira ensuite l'architecture, que tu valideras avant le développement.",
		Button: "Valider et lancer l'Architecte",
		Help:   "Refaire le design garde la spec. Refaire la spec efface le design.",
		Part:   "design",
		Reads:  map[string]bool{"spec": true, "design": true},
		Open:   map[string]bool{"spec": true, "design": true},
	},
	"architecture": {
		Title:  "À toi : l'architecture est prête",
		Intro:  "Cet arrêt porte sur l'architecture, écrite à partir de la spec et du design. La valider lance le développement.",
		Button: "Valider et lancer le développement",
		Help: "Les parties qui suivent celle-ci seront refaites aussi. Si tu choisis la spec ou le design, " +
			"tu valideras la nouvelle maquette avant l'architecture.",
		Part:  "architecture",
		Reads: map[string]bool{"spec": true, "design": true, "architecture": true},
		Open:  map[string]bool{"architecture": true},
	},
	"spec": {
		Title:  "À toi : la spécification est prête",
		Intro:  "La spec et l'architecture sont validés ensemble.",
		Button: "Valider et lancer le développement",
		Help:   "Les parties qui suivent celle-ci seront refaites aussi.",
		Part:   "spec",
		Reads:  map[string]bool{"spec": true, "design": true, "architecture": true},
		Open:   map[string]bool{"spec": true},
	},
}

// stopKind names the stop of the specification a waiting ticket is at, a key of gates.
func stopKind(t store.Ticket) string {
	switch {
	case workflow.AtMockupStop(t):
		return "maquette"
	case workflow.HasDesigner(t):
		return "architecture"
	}
	return "spec"
}

// Gate is the stop of the specification the action block is shown at.
func (v actionView) Gate() gate { return gates[v.Kind] }

// Offers tells whether a change of part can be asked for at this stop.
func (v actionView) Offers(part string) bool {
	switch part {
	case "spec":
		return true
	case "design":
		return v.HasDesign
	case "architecture":
		return v.Kind != "maquette"
	}
	return false
}

// Chosen is the part preselected in a change request: the refused choice if still offered, else the stop's own.
func (v actionView) Chosen() string {
	if v.Offers(v.Typed.Part) {
		return v.Typed.Part
	}
	return v.Gate().Part
}
