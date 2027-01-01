package engine

import (
	"fmt"

	"newton/internal/store"
	"newton/internal/workflow"
)

// contextLimit is the context, in tokens read on the last turn, above which the run of a first realisation is asked to
// stop at the end of its current step.
const contextLimit = 150_000

// contextWarning returns what Newton tells a run of this ticket when its context goes over contextLimit; "" when there
// is nothing to stop: another agent, a correction, an unknown number of steps or a single step left. Newton does not
// know which step is running, hence the reserve about the last one.
func contextWarning(t store.Ticket) string {
	if _, _, ok := workflow.StepRange(t); !ok || t.Agent != "developpeur" || t.StepsTotal-t.StepsDone < 2 {
		return ""
	}
	return fmt.Sprintf("Information de Newton : le contexte de cette exécution dépasse %d 000 tokens, et l'architecture "+
		"compte %d étapes. La règle de tes consignes sur un contexte devenu trop gros s'applique : finis l'étape en cours "+
		"(commit, tests et lint verts), ne commence pas la suivante et rends ton résultat `done` avec `last_step`. Si "+
		"l'étape en cours est l'étape %d, la dernière de l'architecture, rien ne change.",
		contextLimit/1000, t.StepsTotal, t.StepsTotal)
}
