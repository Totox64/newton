package workflow

import (
	"slices"

	"newton/internal/store"
)

// CanTreatFinding reports whether a defect the ticket reported may still be fixed in it: up to the recette.
func CanTreatFinding(t store.Ticket) bool {
	return !t.Archived && slices.Contains([]string{"backlog", "specification", "developpement", "revue", "recette"}, t.Step)
}

// TakeFindings sends to the Developer a ticket holding a defect to be fixed which no Developer run received, and
// reports whether it did. It only moves a ticket whose development is behind it and on which nobody works or is
// expected to answer. It does not look at the pause: that is for the caller to decide.
func TakeFindings(t store.Ticket) (store.Ticket, bool) {
	if !t.FindingsWaiting || t.Archived || t.Agent == "developpeur" || t.State != "idle" && t.State != "validation" {
		return t, false
	}
	switch t.Step {
	case "developpement", "revue", "recette", "integration":
	default:
		return t, false
	}
	t = to(t, "developpeur")
	t.Cause = store.CauseUser
	t.Retries, t.Error = 0, ""
	// The defect is to be checked by the recette, which a CI fix would skip.
	t.CIFix, t.FixBase = false, ""
	t.HeldAgent, t.HeldCause = "", ""
	// As after a send back of the user: whole review and whole recette.
	t.ReviewedSHA, t.TestedSHA = "", ""
	return t, true
}

// TreatSendsBack reports whether treating a defect in t now would send it to the Developer at once.
func TreatSendsBack(t store.Ticket) bool {
	if !CanTreatFinding(t) || t.Paused {
		return false
	}
	t.FindingsWaiting = true
	_, sent := TakeFindings(t)
	return sent
}
