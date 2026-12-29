package engine_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"newton/internal/engine"
	"newton/internal/store"
)

// put writes a small file, with its folders.
func put(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func wantKept(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); err != nil {
			t.Error("disparu :", p, err)
		}
	}
}

func wantGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Error("toujours là :", p, err)
		}
	}
}

// readOnly makes dir read-only, so that nothing can be removed from it. It skips the test when this stops nothing:
// as root, or with the capabilities of "unshare --keep-caps".
func readOnly(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	probe := filepath.Join(dir, "sonde")
	if os.WriteFile(probe, nil, 0o600) == nil {
		os.Remove(probe)
		t.Skip("les droits n'empêchent rien ici (root, ou capacités héritées)")
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestCleanClosedPiecesKeepsWhatTheSheetReads(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir, outside := filepath.Join(root, "7"), filepath.Join(root, "dehors")
	kept := []string{
		put(t, filepath.Join(dir, "capture.png")),
		put(t, filepath.Join(dir, "journal.log")),
		put(t, filepath.Join(dir, "utilisateur", "jointe.png")),
		put(t, filepath.Join(dir, "auditeur", "capture.png")),
		put(t, filepath.Join(outside, "f")),
	}
	put(t, filepath.Join(dir, "newton", "fiche.md"))
	put(t, filepath.Join(dir, "profil-chrome", "Default", "Cookies"))
	put(t, filepath.Join(dir, "depot", "bin", "newton"))
	symlink(t, outside, filepath.Join(dir, "depot", "vers-dehors"))
	symlink(t, outside, filepath.Join(dir, "lien-dossier"))
	symlink(t, filepath.Join(dir, "depot"), filepath.Join(dir, "lien-interne"))
	symlink(t, filepath.Join(outside, "f"), filepath.Join(dir, "lien-fichier"))

	for range 2 { // the second time, there is nothing left to do
		if err := engine.CleanClosedPiecesForTest(dir); err != nil {
			t.Fatal(err)
		}
	}
	wantKept(t, kept...)
	wantKept(t, filepath.Join(dir, "lien-fichier"))
	wantGone(t, filepath.Join(dir, "newton"), filepath.Join(dir, "profil-chrome"), filepath.Join(dir, "depot"),
		filepath.Join(dir, "lien-dossier"), filepath.Join(dir, "lien-interne"))
}

func TestCleanClosedPiecesOfAMissingOrLinkedFolder(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := engine.CleanClosedPiecesForTest(filepath.Join(root, "absent")); err != nil {
		t.Fatal(err)
	}
	kept := put(t, filepath.Join(root, "dehors", "sous", "f"))
	link := filepath.Join(root, "7")
	symlink(t, filepath.Join(root, "dehors"), link)
	if err := engine.CleanClosedPiecesForTest(link); err == nil {
		t.Fatal("un lien à la place du dossier doit être refusé")
	}
	wantKept(t, kept, link)
}

func TestCleanClosedPiecesGoesOnAfterAFailure(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "7")
	put(t, filepath.Join(dir, "a", "f"))
	put(t, filepath.Join(dir, "b", "f"))
	// A folder of a read-only directory cannot be removed from it, and RemoveTree does not change its parent.
	readOnly(t, dir)
	err := engine.CleanClosedPiecesForTest(dir)
	if err == nil {
		t.Fatal("aucune erreur")
	}
	// Both were emptied: the first failure did not stop the second removal.
	wantGone(t, filepath.Join(dir, "a", "f"), filepath.Join(dir, "b", "f"))
}

// cliFolder is the name the CLI gives to the conversations of a run made in dir.
func cliFolder(t *testing.T, dir string) string {
	t.Helper()
	return regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(dir, "-")
}

// conversation writes, as the CLI does, the transcript of a session and the subfolder of this session.
func (b *bench) conversation(t *testing.T, sub int, folder, session string) []string {
	t.Helper()
	dir := filepath.Join(b.data, "subs", strconv.Itoa(sub), "projects", folder)
	return []string{put(t, filepath.Join(dir, session+".jsonl")), put(t, filepath.Join(dir, session, "subagents", "a.jsonl"))}
}

func (b *bench) ticketFolder(t *testing.T, id int64) string {
	t.Helper()
	data, err := filepath.EvalSymlinks(b.data)
	if err != nil {
		t.Fatal(err)
	}
	return cliFolder(t, engine.WorktreeDir(data, "boutique", id))
}

// ran records a finished run of a ticket with this session.
func (b *bench) ran(t *testing.T, id int64, session string) {
	t.Helper()
	r, err := b.s.StartRun(id, 1, "developpeur", "sonnet")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.s.FinishRun(r.ID, "done", store.RunOutcome{SessionID: session, DurationMS: 12, InputTokens: 3, OutputTokens: 4, CostUSD: 0.5}); err != nil {
		t.Fatal(err)
	}
}

func (b *bench) closed(ids ...int64) []store.EndedTicket {
	var out []store.EndedTicket
	for _, id := range ids {
		out = append(out, store.EndedTicket{ID: id, Project: "boutique", ClosedAt: 1})
	}
	return out
}

func TestRemoveConversations(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	for range 11 {
		b.ticket(t, "feature", "T")
	}
	b.ran(t, 1, "s1")
	b.ran(t, 1, "s-ailleurs")
	b.ran(t, 1, "*") // not a session identifier: never used as a name
	b.ran(t, 10, "s10")
	b.ran(t, 11, "s11")
	before, err := b.s.RunsByTicket(1)
	if err != nil {
		t.Fatal(err)
	}
	own := b.ticketFolder(t, 1)
	var gone, kept []string
	gone = append(gone, b.conversation(t, 1, own, "s1")...)
	// A run killed before it could give its session: only the name of the folder tells.
	gone = append(gone, b.conversation(t, 1, own, "coupee")...)
	gone = append(gone, b.conversation(t, 2, own, "s1")...)
	// A folder of another name, as for a very long path: only the session tells.
	gone = append(gone, b.conversation(t, 2, "nom-tronque-abc123", "s-ailleurs")...)
	kept = append(kept, b.conversation(t, 2, "nom-tronque-abc123", "autre")...)
	for _, other := range []string{b.ticketFolder(t, 10), b.ticketFolder(t, 11),
		cliFolder(t, filepath.Join(b.data, "worktrees", "boutique", "eclaireur")), "-tmp-newton-audit"} {
		kept = append(kept, b.conversation(t, 1, other, "gardee")...)
	}
	kept = append(kept, b.conversation(t, 1, b.ticketFolder(t, 10), "s10")...)
	// A link in place of the folder of the ticket, and a link inside it: the targets stay.
	outside := put(t, filepath.Join(t.TempDir(), "f"))
	kept = append(kept, outside)
	linked := filepath.Join(b.data, "subs", "3", "projects", own)
	os.MkdirAll(filepath.Dir(linked), 0o700)
	symlink(t, filepath.Dir(outside), linked)
	symlink(t, filepath.Dir(outside), filepath.Join(b.data, "subs", "1", "projects", own, "vers-dehors"))
	// A link under another name is not entered.
	symlinked := put(t, filepath.Join(filepath.Dir(outside), "s1.jsonl"))
	kept = append(kept, symlinked)
	symlink(t, filepath.Dir(outside), filepath.Join(b.data, "subs", "3", "projects", "lien"))

	for range 2 { // the second time, there is nothing left to do
		if err := b.e.RemoveConversationsForTest(context.Background(), b.closed(1)); err != nil {
			t.Fatal(err)
		}
	}
	wantGone(t, gone...)
	wantGone(t, filepath.Join(b.data, "subs", "1", "projects", own), filepath.Join(b.data, "subs", "2", "projects", own), linked)
	wantKept(t, kept...)
	after, err := b.s.RunsByTicket(1)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal(after, err)
	}
}

func TestRemoveConversationsGoesOnAfterAFailure(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	stuck := b.conversation(t, 1, b.ticketFolder(t, 1), "s1")
	other := b.conversation(t, 2, b.ticketFolder(t, 2), "s2")
	projects := filepath.Join(b.data, "subs", "1", "projects")
	readOnly(t, projects)
	err := b.e.RemoveConversationsForTest(context.Background(), b.closed(1, 2))
	if err == nil || !strings.Contains(err.Error(), "ticket 1") {
		t.Fatal(err)
	}
	// The folder of ticket 1 stays, emptied: it could not be removed from its parent. Ticket 2 was still cleaned.
	wantGone(t, append(stuck, other...)...)
}

func TestRemoveConversationsWithoutSubscriptionFolder(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.ticket(t, "feature", "A")
	if err := b.e.RemoveConversationsForTest(context.Background(), b.closed(1)); err != nil {
		t.Fatal(err)
	}
}

// ticketFiles writes the pieces and the conversations of a ticket.
func (b *bench) ticketFiles(t *testing.T, id int64) []string {
	t.Helper()
	dir := b.e.PiecesDir(id)
	session := "s" + strconv.FormatInt(id, 10)
	b.ran(t, id, session)
	return append(b.conversation(t, 1, b.ticketFolder(t, id), session),
		put(t, filepath.Join(dir, "capture.png")),
		put(t, filepath.Join(dir, "utilisateur", "jointe.png")),
		put(t, filepath.Join(dir, "auditeur", "capture.png")))
}

// closedNow closes these tickets and dates them at the time of the bench.
func (b *bench) closedNow(t *testing.T, ids ...int64) {
	t.Helper()
	for _, id := range ids {
		if _, err := b.s.UpdateTicket(id, func(x *store.Ticket) { x.Archived = true }); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.s.DateClosures(b.clock()); err != nil {
		t.Fatal(err)
	}
}

func (b *bench) removeExpired(t *testing.T) error {
	t.Helper()
	tickets, err := b.s.EndedTickets()
	if err != nil {
		t.Fatal(err)
	}
	return b.e.RemoveExpiredForTest(context.Background(), tickets)
}

func TestExpiredTicketsAreRemovedAfterSevenDays(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	for range 3 {
		b.ticket(t, "feature", "T")
	}
	old, recent, open := b.ticketFiles(t, 1), b.ticketFiles(t, 2), b.ticketFiles(t, 3)
	b.closedNow(t, 1)
	b.advance(24 * time.Hour)
	b.closedNow(t, 2)
	runs, err := b.s.RunsByTicket(1)
	if err != nil {
		t.Fatal(err)
	}

	b.advance(6*24*time.Hour - time.Second)
	if err := b.removeExpired(t); err != nil {
		t.Fatal(err)
	}
	wantKept(t, old...)

	b.advance(time.Second)
	if err := b.removeExpired(t); err != nil {
		t.Fatal(err)
	}
	wantGone(t, old...)
	wantGone(t, b.e.PiecesDir(1))
	wantKept(t, recent...)
	wantKept(t, open...)
	after, err := b.s.RunsByTicket(1)
	if err != nil || !reflect.DeepEqual(runs, after) {
		t.Fatal(after, err)
	}
}

func TestExpiryWithUnknownDateOrLinkedPieces(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	unknown := b.ticketFiles(t, 1)
	outside := put(t, filepath.Join(t.TempDir(), "f"))
	os.MkdirAll(filepath.Dir(b.e.PiecesDir(2)), 0o700)
	symlink(t, filepath.Dir(outside), b.e.PiecesDir(2))
	b.advance(365 * 24 * time.Hour)
	tickets := []store.EndedTicket{{ID: 1, Project: "boutique"}, {ID: 2, Project: "boutique", ClosedAt: 1}}
	if err := b.e.RemoveExpiredForTest(context.Background(), tickets); err != nil {
		t.Fatal(err)
	}
	wantKept(t, unknown...)
	wantKept(t, outside)
	wantGone(t, b.e.PiecesDir(2))
}

func TestExpiryGoesOnAfterAFailure(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	b.ticket(t, "feature", "A")
	b.ticket(t, "feature", "B")
	files := append(b.ticketFiles(t, 1), b.ticketFiles(t, 2)...)
	b.closedNow(t, 1, 2)
	b.advance(7 * 24 * time.Hour)
	// The folders of the tickets cannot be removed from their parent: they are only emptied.
	parent := filepath.Dir(b.e.PiecesDir(1))
	readOnly(t, parent)
	err := b.removeExpired(t)
	if err == nil || !strings.Contains(err.Error(), "ticket 1") || !strings.Contains(err.Error(), "ticket 2") {
		t.Fatal(err)
	}
	wantGone(t, files...)
}
