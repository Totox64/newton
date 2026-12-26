package web

import (
	"strings"

	"newton/internal/store"
)

// prLink is the address of the pull request of a ticket, "" if it has none or if it is not in https.
func prLink(t store.Ticket) string {
	if t.PRNumber == 0 || !strings.HasPrefix(t.PRURL, "https://") {
		return ""
	}
	return t.PRURL
}

// pullWait is the block of the sheet of a ticket whose pull request waits for more than its CI. Kept apart from
// waitView, whose non empty reason would change the state of the card.
type pullWait struct {
	Ready   bool   // the CI is over
	NoCI    bool   // there was no check at all
	Refusal string // why GitHub refused to merge by itself, empty when it did not
}

// pullWaitOf returns the block of a ticket on a pull request platform, nil while the header says enough.
func pullWaitOf(t store.Ticket) *pullWait {
	if t.Step != "integration" || t.State != "ci" || t.Paused || t.PRReady == "" && t.AutoMergeRefusal == "" {
		return nil
	}
	return &pullWait{Ready: t.PRReady != "", NoCI: t.PRReady == "sans ci", Refusal: t.AutoMergeRefusal}
}
