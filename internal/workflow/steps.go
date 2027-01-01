package workflow

import (
	"fmt"

	"newton/internal/store"
)

const (
	// SplitFrom is the number of steps from which a first realisation takes several Développeur runs.
	SplitFrom = 8
	// MaxGroup is the largest number of steps given to one of these runs.
	MaxGroup = 4
)

// StepRange returns the steps of the architecture asked of the next run of a first realisation; ok is false for a
// correction and when the number of steps is unknown. Under SplitFrom, every step left is asked; from SplitFrom, the
// steps left are shared into as few runs as possible, of sizes as equal as possible, the largest first.
func StepRange(t store.Ticket) (first, last int, ok bool) {
	if t.StepsDone >= t.StepsTotal {
		return 0, 0, false
	}
	if t.StepsTotal < SplitFrom {
		return t.StepsDone + 1, t.StepsTotal, true
	}
	left := t.StepsTotal - t.StepsDone
	runs := (left + MaxGroup - 1) / MaxGroup
	size := (left + runs - 1) / runs
	return t.StepsDone + 1, t.StepsDone + size, true
}

// StepGroup returns the steps the next Développeur run is limited to; ok is false when the work is not split, which is
// also the case of the first run of an architecture under SplitFrom.
func StepGroup(t store.Ticket) (first, last int, ok bool) {
	if t.StepsDone == 0 && t.StepsTotal < SplitFrom {
		return 0, 0, false
	}
	return StepRange(t)
}

// LastStep returns the last step of the architecture done by a « done » run of the Développeur: the one it gives, or
// else the last one it was asked. A number outside the steps asked is an unusable outcome. Outside a first realisation,
// it returns 0 and the number given is ignored.
func LastStep(t store.Ticket, o Outcome) (int, error) {
	first, last, ok := StepRange(t)
	if !ok || o.LastStep == nil {
		return last, nil
	}
	if n := *o.LastStep; n >= first && n <= last {
		return n, nil
	}
	return 0, fmt.Errorf("%w : dernière étape %d, un numéro de %d à %d est attendu", ErrBadOutcome, *o.LastStep, first, last)
}
