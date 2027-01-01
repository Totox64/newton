package web

import (
	"newton/internal/store"
	"newton/internal/workflow"
)

// stopKind names the stop of the specification a waiting ticket is at.
func stopKind(t store.Ticket) string {
	switch {
	case workflow.AtMockupStop(t):
		return "maquette"
	case workflow.HasDesigner(t):
		return "architecture"
	}
	return "spec"
}
