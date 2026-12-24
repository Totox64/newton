package workflow

import "newton/internal/store"

const (
	// SplitFrom is the number of steps from which a first realisation takes several Développeur runs.
	SplitFrom = 8
	// MaxGroup is the largest number of steps given to one of these runs.
	MaxGroup = 4
)

// StepGroup returns the steps the next Développeur run must do; ok is false when the work is not split.
// The steps left are shared into as few runs as possible, of sizes as equal as possible, the largest first.
func StepGroup(t store.Ticket) (first, last int, ok bool) {
	if t.StepsDone == 0 && t.StepsTotal < SplitFrom || t.StepsDone >= t.StepsTotal {
		return 0, 0, false
	}
	left := t.StepsTotal - t.StepsDone
	runs := (left + MaxGroup - 1) / MaxGroup
	size := (left + runs - 1) / runs
	return t.StepsDone + 1, t.StepsDone + size, true
}
