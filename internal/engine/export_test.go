package engine

import (
	"context"
	"net"
	"time"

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

// PortsFreeForTest expose portsFree aux tests externes.
var PortsFreeForTest = portsFree

// SetListenForTest remplace net.Listen dans portsFree et rend de quoi le remettre.
func SetListenForTest(f func(network, addr string) (net.Listener, error)) func() {
	old := listen
	listen = f
	return func() { listen = old }
}

// HeldPortsForTest rend le nombre de plages tenues hors tickets.
func (e *Engine) HeldPortsForTest() int {
	e.portMu.Lock()
	defer e.portMu.Unlock()
	return len(e.heldPorts)
}

// SettingsFileForTest expose settingsFile aux tests externes.
func (e *Engine) SettingsFileForTest() (string, error) { return e.settingsFile() }

// DockerForTest expose dockerFor aux tests externes.
func (e *Engine) DockerForTest(runID int64) ([]string, func(), error) {
	return e.dockerFor(runID, "", "")
}

// MarkForTest rend le marqueur d'une exécution de cette instance.
func (e *Engine) MarkForTest(runID int64) string { return e.mark(runID) }

// CleanRunDirsForTest expose cleanRunDirs aux tests externes.
var CleanRunDirsForTest = cleanRunDirs

// DockerForSliceForTest est DockerForTest pour une exécution placée dans une slice plafonnée.
func (e *Engine) DockerForSliceForTest(runID int64, slice string) ([]string, func(), error) {
	return e.dockerFor(runID, slice, "")
}

// PendingMeasuresForTest rend le nombre de jetons de commande rendus par le hook et jamais démarrés.
func (e *Engine) PendingMeasuresForTest() int {
	e.measure.mu.Lock()
	defer e.measure.mu.Unlock()
	return len(e.measure.pending)
}

// MeasureSockForTest rend le socket du hook de cette instance.
func (e *Engine) MeasureSockForTest() string { return e.measure.sock }

// CloseMeasureForTest ferme le service de mesure.
func (e *Engine) CloseMeasureForTest() { e.measure.close() }

// SetWeighForTest impose le poids des commandes : f reçoit la commande et le ticket (0 : Éclaireur).
func (e *Engine) SetWeighForTest(f func(command string, ticketID int64) int) {
	e.measure.mu.Lock()
	defer e.measure.mu.Unlock()
	e.measure.weigh = func(info runInfo, command string) int { return f(command, info.TicketID) }
}

// SetForceAfterForTest règle l'attente au bout de laquelle une commande passe de force.
func (e *Engine) SetForceAfterForTest(d time.Duration) {
	e.measure.mu.Lock()
	defer e.measure.mu.Unlock()
	e.measure.forceAfter = d
}

// SchedForTest rend l'état des points.
func (e *Engine) SchedForTest() SchedState { return e.Sched() }

// WaitedForTest rend le temps d'attente cumulé d'une exécution.
func (e *Engine) WaitedForTest(mark string) time.Duration { return e.measure.waited(mark) }

// LogErrForTest appelle logErr, pour vérifier que l'erreur arrive dans le journal technique.
func (e *Engine) LogErrForTest(what string, err error) { e.logErr(what, err) }

// SetStartGraceForTest règle le délai au bout duquel une commande admise et jamais démarrée rend ses points.
func (e *Engine) SetStartGraceForTest(d time.Duration) {
	e.measure.mu.Lock()
	defer e.measure.mu.Unlock()
	e.measure.startGrace = d
}

// SetStallAfterForTest règle la durée sans passage au bout de laquelle la file est dite bloquée.
func (e *Engine) SetStallAfterForTest(d time.Duration) {
	e.measure.mu.Lock()
	defer e.measure.mu.Unlock()
	e.measure.stallAfter = d
}

// SetProtectAfterForTest règle l'attente au bout de laquelle une commande n'est plus doublée.
func (e *Engine) SetProtectAfterForTest(d time.Duration) {
	e.measure.mu.Lock()
	defer e.measure.mu.Unlock()
	e.measure.protectAfter = d
}

// SetIdleForTest shortens the idle wait: warning threshold, minimal duration of an idle command and reading interval.
func (e *Engine) SetIdleForTest(after, minDur, poll time.Duration) {
	e.measure.mu.Lock()
	defer e.measure.mu.Unlock()
	e.measure.idleAfter, e.measure.idleMin, e.measure.idlePoll = after, minDur, poll
}

// SetMaxCommandForTest shortens the longest duration of a command.
func (e *Engine) SetMaxCommandForTest(d time.Duration) {
	e.measure.mu.Lock()
	defer e.measure.mu.Unlock()
	e.measure.maxCommand = d
}

// SetRestPollForTest shortens the interval between two readings of what a command left behind.
func (e *Engine) SetRestPollForTest(d time.Duration) {
	e.measure.mu.Lock()
	defer e.measure.mu.Unlock()
	e.measure.restPoll = d
}

// SetGoCacheLimitForTest shrinks the maximum size of the Go cache of the agents.
func (e *Engine) SetGoCacheLimitForTest(limit int64) {
	e.goCache = newGoCache(e.d.DataDir, limit)
}

// SetGoCacheTrimForTest replaces the reduction of the Go cache.
func (e *Engine) SetGoCacheTrimForTest(f func(context.Context) (int64, error)) { e.trimGoCache = f }

// CleanClosedPiecesForTest exposes cleanClosedPieces to external tests.
var CleanClosedPiecesForTest = cleanClosedPieces

// RemoveConversationsForTest exposes removeConversations to external tests.
func (e *Engine) RemoveConversationsForTest(ctx context.Context, tickets []store.EndedTicket) error {
	return e.removeConversations(ctx, tickets)
}

// RemoveExpiredForTest exposes removeExpired to external tests.
func (e *Engine) RemoveExpiredForTest(ctx context.Context, tickets []store.EndedTicket) error {
	return e.removeExpired(ctx, tickets)
}

// GoCacheLimitForTest is the maximum size of the Go cache of the agents.
func (e *Engine) GoCacheLimitForTest() int64 { return e.goCache.Limit() }

// PendingNoticesForTest counts the notices and tool uses Newton still holds.
func (e *Engine) PendingNoticesForTest() int {
	e.measure.mu.Lock()
	defer e.measure.mu.Unlock()
	return len(e.measure.notices) + len(e.measure.uses)
}
