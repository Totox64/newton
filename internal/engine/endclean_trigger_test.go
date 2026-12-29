package engine_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
)

// leftovers is what a ticket leaves: working is removed when it closes, read a week later.
type leftovers struct{ working, read []string }

func (b *bench) leftovers(t *testing.T, id int64) leftovers {
	t.Helper()
	dir := b.e.PiecesDir(id)
	l := leftovers{
		working: []string{put(t, filepath.Join(dir, "essai", "profil", "f")), put(t, filepath.Join(dir, "newton", "fiche.md"))},
		read: []string{put(t, filepath.Join(dir, "capture.png")), put(t, filepath.Join(dir, "utilisateur", "jointe.png")),
			put(t, filepath.Join(dir, "auditeur", "capture.png"))},
	}
	l.read = append(l.read, b.conversation(t, 1, b.ticketFolder(t, id), "conv")...)
	return l
}

func wantClosed(t *testing.T, l leftovers) {
	t.Helper()
	wantGone(t, l.working...)
	wantKept(t, l.read...)
}

func wantExpired(t *testing.T, l leftovers) {
	t.Helper()
	wantGone(t, l.working...)
	wantGone(t, l.read...)
}

func wantUntouched(t *testing.T, l leftovers) {
	t.Helper()
	wantKept(t, l.working...)
	wantKept(t, l.read...)
}

// cancel closes a ticket as the user does, and lets the engine work.
func (b *bench) cancel(t *testing.T, id int64) {
	t.Helper()
	if err := b.e.Cancel(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	b.drain()
}

// restart replaces the engine by a new one, as when Newton starts again.
func (b *bench) restart(t *testing.T) {
	t.Helper()
	b.e.Wait()
	b.e = engine.New(b.deps())
	if err := b.e.Recover(); err != nil {
		t.Fatal(err)
	}
	b.e.Wait()
}

func (b *bench) archive(t *testing.T, id int64) {
	t.Helper()
	if _, err := b.s.UpdateTicket(id, func(x *store.Ticket) { x.Archived = true }); err != nil {
		t.Fatal(err)
	}
}

const week = 7 * 24 * time.Hour

func TestMergedTicketIsCleaned(t *testing.T) {
	// Not parallel: toCI changes the environment of the process.
	b := newBench(t)
	b.local = true
	b.ff.set(open("pass"))
	tk := b.toCI(t, "A")
	l := b.leftovers(t, tk.ID)
	wantUntouched(t, l)
	b.poll()
	if got := b.get(t, tk.ID); got.Step != "termine" {
		t.Fatalf("%+v", got)
	}
	wantClosed(t, l)
}

func TestCancelledTicketAndRejectedProposalAreCleaned(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	tk := b.ticket(t, "feature", "A")
	b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.Paused = true })
	p := b.proposal(t, "idée")
	b.drain() // the pass over all the closed tickets is made: only the closing itself can ask for a cleaning
	cancelled, rejected := b.leftovers(t, tk.ID), b.leftovers(t, p.ID)
	b.cancel(t, tk.ID)
	wantClosed(t, cancelled)
	wantUntouched(t, rejected)
	if err := b.e.RejectProposal(p.ID, "non"); err != nil {
		t.Fatal(err)
	}
	b.drain()
	wantClosed(t, rejected)
}

func TestNothingIsCleanedBeforeTheAgentStops(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.happy()
	started, release := make(chan struct{}), make(chan struct{})
	// An agent which takes a while to stop.
	b.f.do("analyste", func(string) { close(started); <-release })
	tk := b.ticket(t, "feature", "A")
	b.e.Tick(context.Background())
	<-started
	l := b.leftovers(t, tk.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := b.e.Cancel(ctx, tk.ID); err == nil {
		t.Fatal("test sans objet : l'agent s'est arrêté")
	}
	b.e.Tick(context.Background())
	wantUntouched(t, l)
	close(release)
	b.e.Wait()
	b.drain()
	wantClosed(t, l)
}

func TestOpenTicketsAreNeverCleaned(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	var all []leftovers
	for _, state := range []string{"idle", "question", "quota", "error", "validation"} {
		tk := b.ticket(t, "feature", state)
		b.s.UpdateTicket(tk.ID, func(x *store.Ticket) { x.State, x.Paused = state, true })
		all = append(all, b.leftovers(t, tk.ID))
	}
	b.drain()
	b.advance(2 * week)
	b.restart(t)
	b.drain()
	for _, l := range all {
		wantUntouched(t, l)
	}
}

func TestClosedTicketExpiresWhileNewtonRuns(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	tk := b.ticket(t, "feature", "A")
	b.drain()
	l := b.leftovers(t, tk.ID)
	b.cancel(t, tk.ID)
	b.advance(week - 10*time.Minute)
	b.drain()
	wantClosed(t, l)
	b.advance(40 * time.Minute) // past the term, and past the next pass over the closed tickets
	b.drain()
	wantExpired(t, l)
}

func TestRestartKeepsTheTerm(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	tk := b.ticket(t, "feature", "A")
	b.drain()
	l := b.leftovers(t, tk.ID)
	b.cancel(t, tk.ID)
	b.advance(3 * 24 * time.Hour)
	b.restart(t)
	b.drain()
	wantClosed(t, l)
	b.advance(4*24*time.Hour - time.Second)
	b.restart(t)
	b.drain()
	wantClosed(t, l)
	b.advance(time.Second)
	b.restart(t) // the term passed while Newton was stopped
	b.drain()
	wantExpired(t, l)
}

func TestTicketsClosedBeforeAreCleanedAtStartup(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	cancelled := b.ticket(t, "feature", "annulé sans date")
	b.archive(t, cancelled.ID)
	merged := b.ticket(t, "feature", "fusionné il y a longtemps")
	b.s.UpdateTicket(merged.ID, func(x *store.Ticket) {
		x.Step, x.MergedAt = "termine", b.clock().Add(-week-time.Hour).Unix()
	})
	lc, lm := b.leftovers(t, cancelled.ID), b.leftovers(t, merged.ID)
	b.restart(t)
	// Recover only takes note of the tickets: it does not delay the start by removing their files.
	wantUntouched(t, lc)
	wantUntouched(t, lm)
	b.drain()
	wantClosed(t, lc)
	wantExpired(t, lm)
	b.advance(week)
	b.drain()
	wantExpired(t, lc)
}

func TestFailedCleaningIsLoggedAndRetried(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	logs := &syncBuffer{}
	d := b.deps()
	d.Log = slog.New(slog.NewTextHandler(logs, nil))
	b.e = engine.New(d)
	stuck, other := b.ticket(t, "feature", "A"), b.ticket(t, "feature", "B")
	for _, id := range []int64{stuck.ID, other.ID} {
		b.s.UpdateTicket(id, func(x *store.Ticket) { x.Paused = true })
	}
	b.drain()
	ls, lo := b.leftovers(t, stuck.ID), b.leftovers(t, other.ID)
	dir := b.e.PiecesDir(stuck.ID)
	readOnly(t, dir)
	b.cancel(t, stuck.ID)
	b.cancel(t, other.ID)
	wantClosed(t, lo)
	if out := logs.String(); !strings.Contains(out, "nettoyage des tickets fermés") || !strings.Contains(out, "ticket 1") {
		t.Fatal(out)
	}
	if got := b.get(t, stuck.ID); !got.Archived || got.State != "idle" || got.Error != "" {
		t.Fatalf("%+v", got)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b.advance(30 * time.Minute)
	b.drain()
	wantClosed(t, ls)
}
