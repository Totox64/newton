package engine

// What Newton removes from the files of a closed ticket: its working folders at once, the rest a while later.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"newton/internal/runner"
	"newton/internal/store"
)

// cleanClosedPieces removes, from the pieces folder dir of a closed ticket, the working folders of the agents and
// that of Newton. The files at its root and the folders of the pieces of the user and of the Auditor stay, since the
// ticket page shows them. A link to a folder goes, never its target. A removal which fails does not stop the others.
func cleanClosedPieces(dir string) error {
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s n'est pas un dossier", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	// All sorted out before any removal: a link to a folder removed first would no longer lead to one.
	var folders []string
	for _, entry := range entries {
		name := entry.Name()
		if name == UserPiecesSub || name == store.CaptureSub {
			continue
		}
		path := filepath.Join(dir, name)
		isDir := entry.IsDir()
		if entry.Type()&fs.ModeSymlink != 0 {
			target, err := os.Stat(path)
			isDir = err == nil && target.IsDir()
		}
		if isDir {
			folders = append(folders, path)
		}
	}
	var errs []error
	for _, path := range folders {
		errs = append(errs, runner.RemoveTree(path))
	}
	return errors.Join(errs...)
}

// closedKept is how long what serves to read a closed ticket is kept: its pieces and its conversations.
const closedKept = 7 * 24 * time.Hour

// expired tells whether a closed ticket has been closed for closedKept. A ticket of unknown date never has. Unix
// seconds are compared: the monotonic clock of Go does not count the time the machine sleeps.
func expired(t store.EndedTicket, now time.Time) bool {
	return t.ClosedAt != 0 && now.Unix()-t.ClosedAt >= int64(closedKept/time.Second)
}

// removeExpired deletes all the pieces and the conversations of those of these closed tickets which have expired. A
// link in place of a pieces folder goes alone. A removal which fails does not stop the others.
func (e *Engine) removeExpired(ctx context.Context, tickets []store.EndedTicket) error {
	now := e.d.Now()
	var old []store.EndedTicket
	var errs []error
	for _, t := range tickets {
		if !expired(t, now) {
			continue
		}
		if ctx.Err() != nil {
			return errors.Join(append(errs, ctx.Err())...)
		}
		old = append(old, t)
		if err := runner.RemoveTree(e.PiecesDir(t.ID)); err != nil {
			errs = append(errs, fmt.Errorf("ticket %d : %w", t.ID, err))
		}
	}
	if len(old) > 0 {
		errs = append(errs, e.removeConversations(ctx, old))
	}
	return errors.Join(errs...)
}

// cleanPeriod is how often all the closed tickets are taken again: a term is then acted on in less than an hour, and
// a failed removal tried again.
const cleanPeriod = 30 * time.Minute

// queueCleaning notes a ticket which has just been closed: its files are cleaned by a coming Tick.
func (e *Engine) queueCleaning(ids ...int64) {
	e.cleanMu.Lock()
	defer e.cleanMu.Unlock()
	for _, id := range ids {
		e.toClean[id] = true
	}
}

// queueClosedTickets notes all the closed tickets, and the time of this pass.
func (e *Engine) queueClosedTickets() {
	tickets, err := e.d.Store.EndedTickets()
	e.logErr("lecture des tickets fermés", err)
	ids := make([]int64, len(tickets))
	for i, t := range tickets {
		ids[i] = t.ID
	}
	e.cleanMu.Lock()
	// Unix seconds, as for the term of a ticket: see expired.
	e.lastSweep = e.d.Now().Unix()
	e.cleanMu.Unlock()
	e.queueCleaning(ids...)
}

// startCleaning cleans in the background the noted tickets on which nothing runs, one such work at a time. The others
// stay noted: an agent is always stopped before its files are removed.
func (e *Engine) startCleaning() {
	e.cleanMu.Lock()
	due := e.d.Now().Unix()-e.lastSweep >= int64(cleanPeriod/time.Second)
	e.cleanMu.Unlock()
	if due {
		e.queueClosedTickets()
	}
	e.cleanMu.Lock()
	defer e.cleanMu.Unlock()
	if e.cleaning || e.trimCtx.Err() != nil {
		return
	}
	taken := map[int64]bool{}
	for id := range e.toClean {
		if !e.busy(id) {
			taken[id] = true
			delete(e.toClean, id)
		}
	}
	if len(taken) == 0 {
		return
	}
	e.cleaning = true
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer func() {
			e.cleanMu.Lock()
			e.cleaning = false
			e.cleanMu.Unlock()
		}()
		e.cleanClosedTickets(e.trimCtx, taken)
	}()
}

// cleanClosedTickets removes what is due of the files of those of these tickets which are closed. A failure goes to
// the log: the next pass tries again. It stops between two removals when Newton stops, so as not to delay a restart.
func (e *Engine) cleanClosedTickets(ctx context.Context, ids map[int64]bool) {
	// A cancelled ticket or a rejected proposal gets its date of closure here.
	e.logErr("datation des tickets fermés", e.d.Store.DateClosures(e.d.Now()))
	ended, err := e.d.Store.EndedTickets()
	if err != nil {
		e.logErr("lecture des tickets fermés", err)
		return
	}
	now := e.d.Now()
	var taken []store.EndedTicket
	for _, t := range ended {
		if !ids[t.ID] {
			continue
		}
		taken = append(taken, t)
		if ctx.Err() != nil {
			return
		}
		// All the pieces of an expired ticket go below.
		if expired(t, now) {
			continue
		}
		if err := cleanClosedPieces(e.PiecesDir(t.ID)); err != nil {
			e.logErr("nettoyage des tickets fermés", fmt.Errorf("ticket %d : %w", t.ID, err))
		}
	}
	if err := e.removeExpired(ctx, taken); ctx.Err() == nil {
		e.logErr("nettoyage des tickets fermés", err)
	}
}

// cliUnsafe matches what the CLI replaces by "-" to name the folder of the conversations held in a directory.
var cliUnsafe = regexp.MustCompile(`[^A-Za-z0-9]`)

// removeConversations deletes, from every subscription, the conversations of the runs of these tickets. The CLI keeps
// them in <data>/subs/<id>/projects/<folder>/, the folder being named after the worktree of the ticket: such a folder
// goes entirely, which covers the runs killed before they gave their session. A folder of another name (very long
// path) only loses the sessions of these tickets. A removal which fails does not stop the others.
func (e *Engine) removeConversations(ctx context.Context, tickets []store.EndedTicket) error {
	data, err := filepath.Abs(e.d.DataDir)
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(data); err == nil {
		data = resolved
	}
	// The ticket of each folder name and of each session, both without any path separator.
	folders, sessions := map[string]int64{}, map[string]int64{}
	var errs []error
	fail := func(ticket int64, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("ticket %d : %w", ticket, err))
		}
	}
	for _, t := range tickets {
		folders[cliUnsafe.ReplaceAllString(WorktreeDir(data, t.Project, t.ID), "-")] = t.ID
		runs, err := e.d.Store.RunsByTicket(t.ID)
		fail(t.ID, err)
		for _, r := range runs {
			if sessionID.MatchString(r.SessionID) {
				sessions[r.SessionID] = t.ID
			}
		}
	}
	subs := filepath.Join(data, "subs")
	for _, sub := range readDirOf(subs, &errs) {
		projects := filepath.Join(subs, sub.Name(), "projects")
		for _, folder := range readDirOf(projects, &errs) {
			if ctx.Err() != nil {
				return errors.Join(append(errs, ctx.Err())...)
			}
			path := filepath.Join(projects, folder.Name())
			if id, ok := folders[folder.Name()]; ok {
				fail(id, runner.RemoveTree(path))
				continue
			}
			// A link is not entered: what it leads to is not a conversation of Newton.
			if !folder.IsDir() {
				continue
			}
			for _, entry := range readDirOf(path, &errs) {
				if id, ok := sessions[strings.TrimSuffix(entry.Name(), ".jsonl")]; ok {
					fail(id, runner.RemoveTree(filepath.Join(path, entry.Name())))
				}
			}
		}
	}
	return errors.Join(errs...)
}

// readDirOf lists dir. A missing directory, or a file in its place, holds nothing; any other error is kept in errs.
func readDirOf(dir string, errs *[]error) []fs.DirEntry {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
		*errs = append(*errs, err)
	}
	return entries
}
