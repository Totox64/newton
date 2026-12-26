package engine

// Before a review or an acceptance test, Newton checks with git alone that the ticket's branch still merges with the
// main branch: a conflict found then costs far less than one found once the pull request is open.

import (
	"context"
	"time"

	"newton/internal/gitops"
	"newton/internal/store"
	"newton/internal/workflow"
)

// mergeCheckValidity is how long a check without conflict holds. A ticket that waits longer before its agent starts
// (pause, quota, no free slot) is checked again.
const mergeCheckValidity = 5 * time.Minute

// mergeCheckDue reports whether the branch of the ticket must be checked before its agent starts.
func (e *Engine) mergeCheckDue(t store.Ticket) bool {
	if !workflow.NeedsMergeCheck(t) {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	at, ok := e.mergeChecked[t.ID]
	return !ok || e.d.Now().Sub(at) >= mergeCheckValidity
}

// mergeCheckJobs starts the checks due among the tickets waiting for an agent that has a subscription to run on, and
// returns how many. They are not agents: they take no place in the limit.
func (e *Engine) mergeCheckJobs(ctx context.Context, tickets []store.Ticket, choose func(int64) (store.Subscription, bool)) int {
	launched := 0
	for _, t := range workflow.Pending(tickets) {
		if _, ok := choose(t.ProjectID); !ok || e.busy(t.ID) || !e.mergeCheckDue(t) {
			continue
		}
		e.job(ctx, t.ID, func(ctx context.Context) { e.checkMerge(ctx, t.ID) })
		launched++
	}
	return launched
}

// checkMerge sends the ticket back to the Developer if its branch conflicts with the up to date main branch, and
// otherwise notes that its agent may start. It touches neither the worktree nor the branch. A check that cannot be
// done holds nothing.
func (e *Engine) checkMerge(ctx context.Context, id int64) {
	t, err := e.d.Store.Ticket(id)
	if err != nil || t.Archived || !workflow.NeedsMergeCheck(t) {
		e.logErr("lecture du ticket à vérifier", err)
		return
	}
	p, err := e.d.Store.Project(t.ProjectID)
	if err != nil {
		e.logErr("lecture du projet à vérifier", err)
		return
	}
	repo, conflict := e.repoDir(p), false
	unlock := e.lockRepo(p)
	if err = gitops.Fetch(ctx, repo); err == nil {
		conflict, err = gitops.Conflicts(ctx, repo, p.DefaultBranch, t.Branch)
	}
	unlock()
	if ctx.Err() != nil {
		return // Newton stops or the ticket is cancelled: nothing was learnt
	}
	e.logErr("vérification du conflit avec la branche principale", err)
	if err != nil || !conflict {
		e.mu.Lock()
		e.mergeChecked[id] = e.d.Now()
		e.mu.Unlock()
		return
	}
	next, applied := e.setTicket(id, func(t store.Ticket) (store.Ticket, bool) {
		if !workflow.NeedsMergeCheck(t) {
			return t, false
		}
		return workflow.EarlyConflict(t, p.DefaultBranch), true
	})
	if applied && next.State != "failed" {
		e.logErr("enregistrement du retour", e.d.Store.AddReturn(id, store.ReturnEarlyConflict, 0))
	}
}

// forgetMergeCheck drops the result of the last check: the next review or acceptance test is checked anew.
func (e *Engine) forgetMergeCheck(id int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.mergeChecked, id)
}
