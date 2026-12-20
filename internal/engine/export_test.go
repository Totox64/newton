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
