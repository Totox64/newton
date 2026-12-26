package workflow

// Discussion threads of a pull request: which ones are waiting for an answer, and the return to the Developer.

import (
	"strconv"

	"newton/internal/forge"
	"newton/internal/store"
)

// ToAnswer keeps the threads that send the ticket back: not resolved, and whose last message is not a reply of Newton.
func ToAnswer(threads []forge.Thread) []forge.Thread {
	var out []forge.Thread
	for _, th := range threads {
		if !th.Resolved && len(th.Messages) > 0 && th.Messages[len(th.Messages)-1].Answers == "" {
			out = append(out, th)
		}
	}
	return out
}

// Discuss sends the ticket back to the Developer with threads, as ToAnswer kept them: they replace those of the
// previous return. logs are those of a CI that is red at the same time, empty otherwise: a single return carries both.
// No number of returns stops the ticket.
func Discuss(t store.Ticket, threads []forge.Thread, logs, head string) store.Ticket {
	from := "discussion"
	if logs != "" {
		from = "ci"
	}
	t = fix(t, from, logs, head)
	t.Cause = store.CauseDiscussion
	given := make([]store.ReviewThread, len(threads))
	for i, th := range threads {
		g := store.ReviewThread{ID: th.ID, Where: th.Path, Omitted: th.Omitted}
		if th.Line > 0 {
			g.Where += ":" + strconv.Itoa(th.Line)
		}
		for _, m := range th.Messages {
			g.LastID = m.ID
			g.Messages = append(g.Messages, store.ReviewMessage{Author: m.Author, Text: m.Text})
		}
		given[i] = g
	}
	t.Threads = store.NewReviewThreads(given)
	return t
}
