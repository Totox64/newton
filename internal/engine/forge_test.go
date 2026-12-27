package engine_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"newton/internal/forge"
)

// fakeForge joue une plateforme en mémoire : les états de PR sont rendus dans l'ordre, le dernier est rejoué.
type fakeForge struct {
	mu            sync.Mutex
	statuses      []forge.Status
	existing      *forge.PR // PR ouverte pour la branche, rendue par OpenPR
	next          int
	mergeMessages []string // messages de fusion reçus par Merge
	logs          string
	openErr       error
	openFails     int // nombre d'appels d'OpenPR qui échouent avant de réussir
	statusErr     error
	closeErr      error
	stateErr      error // erreur de PRState
	blockPR       int   // non nul : Status de cette PR attend blockCh ou l'annulation du contexte
	blockCh       chan struct{}
	stateCh       chan struct{} // non nil : PRState attend sa fermeture ou l'annulation du contexte
	closeCh       chan struct{} // idem pour Close
	mergeErr      error
	refusal       string // answer of a declined AutoMerge
	autoMergeErr  error
	threads       []forge.Thread // discussion threads of the pull request
	threadsErr    error
	replyErr      map[string]error // by thread
	replies       []string         // bodies posted
	reviews       []forge.Thread   // summaries of the reviews
	reviewsErr    error
	commentErr    error
	comments      []string        // general comments posted
	logsBlock     chan struct{}   // non nil : FailedLogs attend sa fermeture ou l'annulation du contexte
	rerunOK       bool            // Rerun is accepted; refused by default
	rerunErr      error           // error of a refused Rerun
	reruns        [][]forge.Check // checks received by each Rerun
	calls         []string
	bodies        []string
}

func (f *fakeForge) record(format string, a ...any) {
	f.calls = append(f.calls, fmt.Sprintf(format, a...))
}

func (f *fakeForge) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeForge) set(s ...forge.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = s
}

func (f *fakeForge) OpenPR(_ context.Context, _, branch, base, title, body string) (forge.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openErr != nil {
		f.record("OpenPR erreur")
		return forge.PR{}, f.openErr
	}
	if f.openFails > 0 {
		f.openFails--
		f.record("OpenPR erreur")
		return forge.PR{}, errors.New("gh pr create : réseau coupé")
	}
	// Comme « gh pr list --state open » : une PR fusionnée ou fermée n'est pas reprise.
	if f.existing != nil && (len(f.statuses) == 0 || f.statuses[0].State == "" || f.statuses[0].State == "OPEN") {
		f.record("OpenPR reprise %d", f.existing.Number)
		return *f.existing, nil
	}
	f.next++
	pr := forge.PR{Number: f.next, URL: fmt.Sprintf("https://github.com/a/b/pull/%d", f.next)}
	f.existing = &pr
	f.record("OpenPR création %s %s %s", branch, base, title)
	f.bodies = append(f.bodies, body)
	return pr, nil
}

func (f *fakeForge) Status(ctx context.Context, _ string, pr forge.PR, _, _ string) (forge.Status, error) {
	f.mu.Lock()
	f.record("Status %d", pr.Number)
	if f.blockPR != 0 && pr.Number == f.blockPR {
		ch := f.blockCh
		f.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return forge.Status{}, ctx.Err()
		}
		f.mu.Lock()
	}
	defer f.mu.Unlock()
	if f.statusErr != nil {
		return forge.Status{}, f.statusErr
	}
	s := forge.Status{State: "OPEN", Mergeable: "MERGEABLE"}
	if len(f.statuses) > 0 {
		s = f.statuses[0]
		if len(f.statuses) > 1 {
			f.statuses = f.statuses[1:]
		}
	}
	if s.HeadSHA == "" {
		s.HeadSHA = "h1"
	}
	return s, nil
}

func (f *fakeForge) FailedLogs(ctx context.Context, _ string, _ []forge.Check) (string, error) {
	f.mu.Lock()
	f.record("FailedLogs")
	block := f.logsBlock
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logs, nil
}

func (f *fakeForge) Rerun(_ context.Context, _ string, checks []forge.Check) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Rerun")
	f.reruns = append(f.reruns, checks)
	if f.rerunOK {
		return nil
	}
	if f.rerunErr != nil {
		return f.rerunErr
	}
	return errors.New("gh run rerun : refusé")
}

// fakeMerger plays a local remote: the same fake, on which Newton merges itself.
type fakeMerger struct{ *fakeForge }

func (f fakeMerger) Merge(_ context.Context, _ string, pr forge.PR, _, _, method, head, message string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mergeMessages = append(f.mergeMessages, message)
	f.record("Merge %d %s %s", pr.Number, method, head)
	return f.mergeErr
}

func (f *fakeForge) AutoMerge(_ context.Context, _ string, pr forge.PR, method, title string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("AutoMerge %d %s %s", pr.Number, method, title)
	return f.refusal, f.autoMergeErr
}

func (f *fakeForge) Threads(context.Context, string, forge.PR) ([]forge.Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Threads")
	if f.threadsErr != nil {
		return nil, f.threadsErr
	}
	out := slices.Clone(f.threads)
	for i := range out {
		out[i].Messages = slices.Clone(out[i].Messages)
	}
	return out, nil
}

func (f *fakeForge) setThreads(t ...forge.Thread) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.threads = t
}

// Reply posts in the thread of the fake, which shows it at the next read, as GitHub does.
func (f *fakeForge) Reply(_ context.Context, _, threadID, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Reply %s", threadID)
	if err := f.replyErr[threadID]; err != nil {
		return err
	}
	f.replies = append(f.replies, body)
	for i := range f.threads {
		if f.threads[i].ID != threadID {
			continue
		}
		last := f.threads[i].Messages[len(f.threads[i].Messages)-1].ID
		if !strings.HasSuffix(body, forge.ReplyMark(last)) {
			last = ""
		}
		text, _, _ := strings.Cut(body, "\n\n<!-- newton:")
		f.threads[i].Messages = append(slices.Clone(f.threads[i].Messages),
			forge.Message{ID: threadID + "-reply-" + strconv.Itoa(len(f.replies)), Author: "newton", Text: text, Answers: last})
	}
	return nil
}

func (f *fakeForge) Reviews(context.Context, string, forge.PR) ([]forge.Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Reviews")
	if f.reviewsErr != nil {
		return nil, f.reviewsErr
	}
	out := slices.Clone(f.reviews)
	for i := range out {
		out[i].Messages = slices.Clone(out[i].Messages)
	}
	return out, nil
}

func (f *fakeForge) setReviews(t ...forge.Thread) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reviews = t
}

// Comment posts on the fake: a reply mark ends the thread of its review at the next read, as GitHub does.
func (f *fakeForge) Comment(_ context.Context, _ string, pr forge.PR, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Comment %d", pr.Number)
	if f.commentErr != nil {
		return f.commentErr
	}
	f.comments = append(f.comments, body)
	for i := range f.reviews {
		id := f.reviews[i].ID
		if text, ok := strings.CutSuffix(body, "\n\n"+forge.ReplyMark(id)); ok {
			f.reviews[i].Messages = append(slices.Clone(f.reviews[i].Messages),
				forge.Message{ID: id + "-reply", Author: "newton", Text: text, Answers: id})
		}
	}
	return nil
}

func (f *fakeForge) Close(ctx context.Context, _ string, pr forge.PR) error {
	f.mu.Lock()
	ch := f.closeCh
	f.mu.Unlock()
	if ch != nil {
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("Close %d", pr.Number)
	return f.closeErr
}

func (f *fakeForge) PRState(ctx context.Context, _ string, pr forge.PR) (string, error) {
	f.mu.Lock()
	f.record("PRState %d", pr.Number)
	ch := f.stateCh
	f.mu.Unlock()
	if ch != nil {
		select {
		case <-ch:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stateErr != nil {
		return "", f.stateErr
	}
	if len(f.statuses) > 0 && f.statuses[0].State != "" {
		return f.statuses[0].State, nil
	}
	return "OPEN", nil
}

// États de PR courants.
func open(buckets ...string) forge.Status {
	s := forge.Status{State: "OPEN", Mergeable: "MERGEABLE"}
	for _, b := range buckets {
		s.Checks = append(s.Checks, forge.Check{Name: "test", Bucket: b, Link: "https://github.com/a/b/actions/runs/9/job/1"})
	}
	return s
}
