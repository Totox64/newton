package workflow

// Discussion threads of a pull request: which ones are waiting for an answer, and the return to the Developer.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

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
		const date = "02/01/2006 à 15:04 UTC"
		if !th.ReviewedAt.IsZero() {
			g.Review, g.Where = true, "synthèse de la revue du "+th.ReviewedAt.UTC().Format(date)
		}
		if !th.CommentedAt.IsZero() {
			g.Comment, g.Where = true, "commentaire général du "+th.CommentedAt.UTC().Format(date)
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

// maxReply bounds a reply, in characters: GitHub refuses a comment of more than 65,536.
const maxReply = 60_000

// Reply is the answer of the Developer to one thread, known by its number in the brief.
type Reply struct {
	Thread int
	Text   string
}

// Unanswered says whether some threads of the ticket still wait for the reply of Newton.
func Unanswered(t store.Ticket) bool {
	return slices.ContainsFunc(t.Threads.List(), func(th store.ReviewThread) bool { return !th.Answered })
}

// TakeReplies notes the replies of the Developer on the threads of the ticket, numbered from 1: each one needs its
// own, and they replace those of the previous pass. Without any thread to answer, replies are ignored.
func TakeReplies(t store.Ticket, replies []Reply) (store.ReviewThreads, error) {
	if !Unanswered(t) {
		return t.Threads, nil
	}
	threads := t.Threads.List()
	texts := make([]string, len(threads))
	for _, r := range replies {
		if r.Thread < 1 || r.Thread > len(threads) {
			return "", fmt.Errorf("%w : réponse à un fil %d inconnu", ErrBadOutcome, r.Thread)
		}
		texts[r.Thread-1] = strings.TrimSpace(r.Text)
	}
	for i, text := range texts {
		if text == "" {
			return "", fmt.Errorf("%w : réponse manquante pour le fil %d", ErrBadOutcome, i+1)
		}
		if long := []rune(text); len(long) > maxReply {
			text = string(long[:maxReply])
		}
		threads[i].Reply = text
	}
	return store.NewReviewThreads(threads), nil
}
