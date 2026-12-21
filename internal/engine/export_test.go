package engine

import (
	"context"

	"newton/internal/store"
)

// ParseOutcomeForTest expose parseOutcome aux tests externes.
var ParseOutcomeForTest = parseOutcome

// IntegrationJobsForTest lance les travaux d'intégration sur une liste de tickets périmée.
func (e *Engine) IntegrationJobsForTest(ctx context.Context, tickets []store.Ticket) int {
	return e.integrationJobs(ctx, tickets)
}

// MemoryEntriesForTest dit si le moteur garde encore une entrée en mémoire pour ce ticket.
func (e *Engine) MemoryEntriesForTest(id int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, a := e.polled[id]
	_, b := e.pollErrors[id]
	_, c := e.cleaned[id]
	return a || b || c
}

// AllocPortsForTest expose allocPorts aux tests externes.
func (e *Engine) AllocPortsForTest(ticketID int64) (int, error) { return e.allocPorts(ticketID) }

// AgentSettingsForTest expose agentSettings aux tests externes.
var AgentSettingsForTest = agentSettings

// RunDirForTest rend le dossier des sockets des exécutions de cette instance.
func (e *Engine) RunDirForTest() string { return e.d.RunDir }
