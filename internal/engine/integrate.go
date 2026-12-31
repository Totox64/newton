package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"newton/internal/forge"
	"newton/internal/gitops"
	"newton/internal/store"
	"newton/internal/workflow"
)

const (
	// maxPollErrors : lectures ratées de suite de l'état d'une PR avant d'arrêter le ticket.
	maxPollErrors = 10
	// cleanupRetry : délai entre deux tentatives de nettoyage d'un ticket annulé ou terminé.
	cleanupRetry = 10 * time.Minute
	// maxCleanupTries : essais du nettoyage distant (PR, branche distante) avant d'abandonner.
	maxCleanupTries = 6
)

func (e *Engine) forgeOf(p store.Project) forge.Forge { return e.d.Forge(p.RemoteURL) }

func prOf(t store.Ticket) forge.PR { return forge.PR{Number: t.PRNumber, URL: t.PRURL} }

// prTitle est le titre de la PR du ticket, aussi message du commit de fusion.
func prTitle(t store.Ticket) string { return workflow.PRTitle(t) }

// integrationJobs lance les travaux d'intégration dus : préparer et ouvrir les PR, lire la CI, nettoyer.
// Rend le nombre de travaux lancés. Ces travaux ne sont pas des agents : ils ne comptent pas dans la limite.
func (e *Engine) integrationJobs(ctx context.Context, tickets []store.Ticket) int {
	now := e.d.Now()
	launched := 0
	for _, t := range tickets {
		if t.Step != "integration" || t.Paused || e.busy(t.ID) {
			continue
		}
		switch t.State {
		case "idle":
			if ok, err := e.d.Store.Claim(t.ID, "idle"); err != nil || !ok {
				e.logErr("prise d'un ticket à intégrer", err)
				continue
			}
			e.job(ctx, t.ID, func(ctx context.Context) { e.integrate(ctx, t.ID) })
			launched++
		case "ci":
			e.mu.Lock()
			due := now.Sub(e.polled[t.ID]) >= workflow.CIPoll
			if due {
				e.polled[t.ID] = now
			}
			e.mu.Unlock()
			if due {
				e.job(ctx, t.ID, func(ctx context.Context) { e.poll(ctx, t.ID) })
				launched++
			}
		}
	}
	// Nettoyage différé : tickets annulés ou terminés dont l'espace de travail n'a pas pu être supprimé.
	archived, err := e.d.Store.ArchivedWithBranch()
	e.logErr("lecture des tickets à nettoyer", err)
	for _, t := range tickets {
		if t.Step == "termine" && t.Branch != "" {
			archived = append(archived, t)
		}
	}
	for _, t := range archived {
		if e.busy(t.ID) || !e.cleanupDue(t.ID, now) {
			continue
		}
		e.job(ctx, t.ID, func(ctx context.Context) {
			if p, err := e.d.Store.Project(t.ProjectID); err == nil {
				e.logErr("nettoyage différé du ticket", e.cleanup(ctx, p, t))
			}
		})
		launched++
	}
	return launched
}

// cleanupDue dit si une tentative de nettoyage est permise maintenant, et la note.
func (e *Engine) cleanupDue(id int64, now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if last, ok := e.cleaned[id]; ok && now.Sub(last) < cleanupRetry {
		return false
	}
	e.cleaned[id] = now
	return true
}

// busy dit si un travail (agent ou intégration) tourne pour ce ticket.
func (e *Engine) busy(id int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.runs[id]
	return ok
}

// job lance un travail sur un ticket dans une goroutine suivie, arrêtable par Cancel.
func (e *Engine) job(ctx context.Context, ticketID int64, fn func(context.Context)) {
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	e.mu.Lock()
	e.runs[ticketID] = running{cancel: cancel, done: done}
	e.mu.Unlock()
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer e.Wake()
		defer func() {
			e.mu.Lock()
			delete(e.runs, ticketID)
			e.mu.Unlock()
			cancel()
			close(done)
		}()
		defer func() {
			if r := recover(); r != nil {
				retry := false
				_, applied := e.setTicket(ticketID, func(t store.Ticket) (store.Ticket, bool) {
					if t.State != "running" {
						return t, false
					}
					return failedIn(t, fmt.Sprintf("erreur interne : %v", r), &retry), true
				})
				e.noteRetry(ticketID, retry, applied)
			}
		}()
		fn(runCtx)
	}()
}

// setTicket applique fn au ticket s'il n'est pas annulé ; fn dit si elle a changé quelque chose.
// Rend le ticket obtenu et dit si fn l'a appliquée.
func (e *Engine) setTicket(id int64, fn func(store.Ticket) (store.Ticket, bool)) (store.Ticket, bool) {
	applied := false
	t, err := e.d.Store.UpdateTicket(id, func(x *store.Ticket) {
		if x.Archived {
			return
		}
		if next, ok := fn(*x); ok {
			*x = next
			applied = true
		}
	})
	e.logErr("mise à jour d'un ticket en intégration", err)
	return t, applied
}

// failedIn applique l'échec d'un travail d'intégration (une relance, puis l'arrêt) et note la relance au journal.
// Doit être appelée depuis fn de setTicket : retry est lu après l'écriture par noteRetry.
func failedIn(t store.Ticket, msg string, retry *bool) store.Ticket {
	t = workflow.Failed(t, msg)
	*retry = t.State == "idle"
	return t
}

// noteRetry écrit l'événement « relance » d'un travail d'intégration, si le ticket a été relancé.
func (e *Engine) noteRetry(id int64, retry bool, applied bool) {
	if retry && applied {
		e.event(store.Event{Kind: store.EventRelance, TicketID: id, Message: "Relance automatique de l'intégration après un échec"})
	}
}

// integrate prépare un ticket pris à l'étape d'intégration : contrôle des fichiers de CI, push, ouverture de la PR.
func (e *Engine) integrate(ctx context.Context, id int64) {
	fail := func(msg string) {
		retry := false
		_, applied := e.setTicket(id, func(t store.Ticket) (store.Ticket, bool) {
			if t.State != "running" {
				return t, false
			}
			if ctx.Err() != nil {
				t.State = "idle" // Newton s'arrête : l'intégration reprendra au démarrage
				return t, true
			}
			return failedIn(t, msg, &retry), true
		})
		e.noteRetry(id, retry, applied)
	}
	running := func(apply func(store.Ticket) store.Ticket) {
		e.setTicket(id, func(t store.Ticket) (store.Ticket, bool) {
			if t.State != "running" {
				return t, false
			}
			return apply(t), true
		})
	}
	t, err := e.d.Store.Ticket(id)
	if err != nil {
		e.logErr("lecture du ticket à intégrer", err)
		return
	}
	if t.Archived {
		// Annulé entre la prise et le départ : on ne touche à rien (comme le chemin des agents).
		_, err := e.d.Store.UpdateTicket(id, func(x *store.Ticket) {
			if x.State == "running" {
				x.State = "idle"
			}
		})
		e.logErr("ticket annulé avant son intégration", err)
		return
	}
	p, err := e.d.Store.Project(t.ProjectID)
	if err != nil {
		fail("projet introuvable")
		return
	}
	if t.Branch == "" {
		fail("le ticket n'a pas de branche")
		return
	}
	repo, wt := e.repoDir(p), e.worktreeDir(p, t.ID)
	if t.PRNumber != 0 {
		// La PR a pu être fusionnée sans que Newton ait pu le noter (arrêt pendant la fusion, erreur réseau).
		s, err := e.prStatus(ctx, p, t)
		if err != nil {
			fail(err.Error())
			return
		}
		if s.State == "MERGED" {
			e.finish(ctx, p, t)
			return
		}
	}
	unlock := e.lockRepo(p)
	err = gitops.Fetch(ctx, repo)
	unlock()
	if err != nil {
		fail(err.Error())
		return
	}
	hash, files, err := e.ciCheck(ctx, p, t)
	if err != nil {
		fail(err.Error())
		return
	}
	if files != "" && hash != t.CIApproved {
		running(func(t store.Ticket) store.Ticket { return workflow.StopForCIFiles(t, hash, files) })
		return
	}
	if n, err := gitops.Ahead(ctx, wt, "origin/"+p.DefaultBranch); err != nil {
		fail(err.Error())
		return
	} else if n == 0 {
		running(func(t store.Ticket) store.Ticket { return workflow.NoCommit(t, p.DefaultBranch) })
		return
	}
	head, err := gitops.Head(ctx, wt)
	if err != nil {
		fail(err.Error())
		return
	}
	unlock = e.lockRepo(p)
	remote, err := gitops.RemoteHead(ctx, repo, t.Branch)
	switch {
	case err != nil:
	case remote == head: // déjà poussé (arrêt de Newton juste après le push)
	case remote != "" && remote != t.PushedSHA:
		unlock()
		running(func(t store.Ticket) store.Ticket {
			t.State = "failed"
			t.Error = fmt.Sprintf("La branche distante %s a reçu des commits qui ne viennent pas de Newton : "+
				"Newton ne les écrase pas. Intègre-les dans le worktree du ticket ou supprime-les, puis relance.", t.Branch)
			return t
		})
		return
	default:
		err = gitops.Push(ctx, wt, t.Branch, remote)
	}
	unlock()
	if err != nil {
		fail(err.Error())
		return
	}
	passes, err := e.d.Store.Passes(t.ID)
	if err != nil {
		fail(err.Error())
		return
	}
	body := prBody(passes["spec"])
	f := e.forgeOf(p)
	pr, err := f.OpenPR(ctx, repo, t.Branch, p.DefaultBranch, prTitle(t), body)
	if err != nil {
		fail(err.Error())
		return
	}
	// The pull request is noted before what follows: a failure there is retried on the same one.
	running(func(t store.Ticket) store.Ticket {
		if pr.Number != t.PRNumber || head != t.PushedSHA {
			t.Retries = 0 // un push réussi vaut une étape réussie ; la relance d'un échec de fusion ne pousse rien
		}
		t.PRNumber, t.PRURL, t.PushedSHA = pr.Number, pr.URL, head
		return t
	})
	// Replies go once the fix is pushed, and before GitHub is asked to merge it.
	threads, err := e.postReplies(ctx, p, t, pr)
	if err != nil {
		fail(err.Error())
		return
	}
	// Asked again after each push. A local remote has nothing to ask: Newton merges it itself.
	refusal := ""
	if _, local := f.(forge.Merger); !local {
		if refusal, err = f.AutoMerge(ctx, repo, pr, p.MergeMethod, prTitle(t)); err != nil {
			fail(err.Error())
			return
		}
	}
	now := e.d.Now()
	if pr.Number != 0 {
		// La CI démarre à peine : première lecture après le délai. Une intégration locale est lue tout de suite.
		e.mu.Lock()
		e.polled[id] = now
		e.mu.Unlock()
	}
	_, opened := e.setTicket(id, func(x store.Ticket) (store.Ticket, bool) {
		if x.State != "running" {
			return x, false
		}
		x = workflow.OpenedPR(x, pr, now.Unix())
		x.AutoMergeRefusal, x.Threads = refusal, threads
		return x, true
	})
	// t is the ticket as it was before this integration: the same refusal on the same PR is noted once.
	if opened && refusal != "" && (refusal != t.AutoMergeRefusal || pr.Number != t.PRNumber) {
		e.event(store.Event{Kind: store.EventFusionAutoRefusee, TicketID: id,
			Message: fmt.Sprintf("PR #%d : %s. La PR est à fusionner à la main.", pr.Number, strings.TrimSuffix(refusal, "."))})
	}
}

// discussions reads everything of a pull request that can send its ticket back: the threads on the code, then the
// summaries of the reviews and the general comments.
func discussions(ctx context.Context, f forge.Forge, repo string, pr forge.PR) ([]forge.Thread, error) {
	threads, err := f.Threads(ctx, repo, pr)
	if err != nil {
		return nil, err
	}
	reviews, err := f.Reviews(ctx, repo, pr)
	if err != nil {
		return nil, err
	}
	return append(threads, reviews...), nil
}

// postReplies posts the reply of the Developer in each thread given to them, without resolving any, and returns the
// threads of the ticket marked as answered. The summary of a review and a general comment have no thread on GitHub:
// their reply is a general comment naming the review or the comment. A failure leaves them unmarked: the reply mark keeps the next try from posting twice.
// A thread deleted since cannot be answered: it is skipped.
func (e *Engine) postReplies(ctx context.Context, p store.Project, t store.Ticket, pr forge.PR) (store.ReviewThreads, error) {
	if !workflow.Unanswered(t) {
		return t.Threads, nil
	}
	f, repo := e.forgeOf(p), e.repoDir(p)
	current, err := discussions(ctx, f, repo, pr)
	if err != nil {
		return "", err
	}
	threads := t.Threads.List()
	for i, th := range threads {
		if th.Answered || th.Reply == "" {
			continue
		}
		j := slices.IndexFunc(current, func(c forge.Thread) bool { return c.ID == th.ID })
		posted := j >= 0 && slices.ContainsFunc(current[j].Messages, func(m forge.Message) bool { return m.Answers == th.LastID })
		if j >= 0 && !posted {
			mark := "\n\n" + forge.ReplyMark(th.LastID)
			var err error
			// general posts the reply as a general comment naming what it answers. The name is between backticks so that
			// its owner is not notified.
			general := func(to string) error {
				return f.Comment(ctx, repo, pr, fmt.Sprintf("Réponse %s %s par `%s` :\n\n%s", to, th.Where, th.Messages[0].Author, th.Reply)+mark)
			}
			switch {
			case th.Review:
				err = general("à la")
			case th.Comment:
				err = general("au")
			default:
				err = f.Reply(ctx, repo, th.ID, th.Reply+mark)
			}
			if err != nil {
				return "", err
			}
		}
		threads[i].Answered = true
	}
	return store.NewReviewThreads(threads), nil
}

// poll lit l'état de la PR d'un ticket en attente de CI et en tire la suite. Une lecture qui ne change rien
// n'écrit rien en base.
func (e *Engine) poll(ctx context.Context, id int64) {
	t, err := e.d.Store.Ticket(id)
	if err != nil || t.Archived || t.State != "ci" {
		e.logErr("lecture du ticket en attente de CI", err)
		return
	}
	p, err := e.d.Store.Project(t.ProjectID)
	if err != nil {
		e.logErr("lecture du projet en attente de CI", err)
		return
	}
	f, repo := e.forgeOf(p), e.repoDir(p)
	s, err := e.prStatus(ctx, p, t)
	if err != nil {
		e.pollFailed(ctx, id, err)
		return
	}
	inCI := func(apply func(store.Ticket) store.Ticket) (store.Ticket, bool) {
		return e.setTicket(id, func(t store.Ticket) (store.Ticket, bool) {
			if t.State != "ci" {
				return t, false
			}
			return apply(t), true
		})
	}
	// back note le retour du ticket au Développeur.
	back := func(origin string, t store.Ticket, applied bool) {
		if applied && t.Agent == "developpeur" {
			e.logErr("enregistrement du retour", e.d.Store.AddReturn(id, origin, 0))
		}
	}
	// failedLogs reads the logs of the failed checks; false when Newton is stopping: the CI will be read again.
	failedLogs := func() (string, bool) {
		logs, err := f.FailedLogs(ctx, repo, s.Checks)
		if ctx.Err() != nil {
			return "", false
		}
		if err != nil {
			logs = "Journaux indisponibles : " + err.Error()
		}
		return logs, true
	}
	var threads []forge.Thread // discussion threads, review summaries and general comments to answer, read below
	// discuss sends the ticket back with the threads; logs are those of a CI that is red at the same time.
	discuss := func(logs string) (store.Ticket, bool) {
		nt, ok := inCI(func(t store.Ticket) store.Ticket {
			return workflow.Discuss(t, threads, logs, s.HeadSHA)
		})
		back(store.ReturnDiscussion, nt, ok)
		if ok {
			message := discussionMessage(nt)
			if logs != "" {
				message += fmt.Sprintf(" CI en échec transmise en même temps : %s.", workflow.CISignature(s.Checks))
			}
			e.event(store.Event{Kind: store.EventRetourDiscussion, TicketID: id, Message: message})
		}
		return nt, ok
	}
	red := func(logs string) (store.Ticket, bool) {
		if len(threads) > 0 {
			return discuss(cmp.Or(logs, "Journaux indisponibles."))
		}
		nt, ok := inCI(func(t store.Ticket) store.Ticket {
			return workflow.CIRed(t, logs, s.HeadSHA)
		})
		back(store.ReturnCI, nt, ok)
		return nt, ok
	}
	if t.CIRerunChecks != "" && t.CIRerunSHA != s.HeadSHA {
		// The head moved during a rerun: it will never have an outcome.
		if nt, ok := inCI(forgetRerun); ok {
			t.CIRerunChecks = nt.CIRerunChecks
		}
	}
	if next := workflow.ChecksRestarted(t, s, e.d.Now().Unix()); next != t {
		nt, ok := inCI(func(x store.Ticket) store.Ticket { return workflow.ChecksRestarted(x, s, e.d.Now().Unix()) })
		if !ok {
			return
		}
		t = nt
	}
	rerunning := t.CIRerunChecks != ""
	if len(s.Checks) > 0 {
		e.markNoCI(p, false)
	}
	since := e.d.Now().Sub(time.Unix(t.CISince, 0))
	d := workflow.DecideRerun(t, s, workflow.Decide(s, since), since)
	// Threads, summaries and comments are only read once the checks are over, on a pull request that GitHub could merge or that is red.
	if _, local := f.(forge.Merger); !local &&
		(d == workflow.Merge || d == workflow.MergeNoCI || d == workflow.Red || d == workflow.Rerun) {
		all, err := discussions(ctx, f, repo, prOf(t))
		if err != nil {
			e.pollFailed(ctx, id, err)
			return
		}
		threads = workflow.ToAnswer(all)
	}
	e.mu.Lock()
	delete(e.pollErrors, id)
	e.mu.Unlock()
	switch d {
	case workflow.Wait:
	case workflow.Merge, workflow.MergeNoCI:
		if rerunning {
			// Forgotten before merging, so that a merge tried again does not note the outcome twice.
			if nt, ok := inCI(forgetRerun); !ok || nt.CIRerunChecks != "" {
				return
			}
			e.event(store.Event{Kind: store.EventRelanceCIVerte, TicketID: id,
				Message: fmt.Sprintf("La CI est passée au vert après la relance (commit %s).", shortSHA(s.HeadSHA))})
		}
		noCI := d == workflow.MergeNoCI
		if m, local := f.(forge.Merger); local {
			e.merge(ctx, m, p, t, s, noCI)
			return
		}
		// GitHub merges, or the user: Newton only notes that the CI is over.
		e.markNoCI(p, noCI)
		if len(threads) > 0 {
			discuss("")
			return
		}
		if workflow.Ready(t, noCI) != t {
			inCI(func(t store.Ticket) store.Ticket { return workflow.Ready(t, noCI) })
		}
	case workflow.Rerun:
		logs, ok := failedLogs()
		if !ok {
			return
		}
		e.rerunCI(ctx, p, t, s, logs, red)
	case workflow.Red:
		logs, ok := failedLogs()
		if !ok {
			return
		}
		if _, ok := red(logs); ok && rerunning {
			e.event(store.Event{Kind: store.EventRelanceCIEchec, TicketID: id,
				Message: fmt.Sprintf("Encore en échec après la relance : %s (commit %s). Retour au Développeur.",
					workflow.CISignature(s.Checks), shortSHA(s.HeadSHA))})
		}
	case workflow.Conflicting:
		// La branche principale a avancé : le Développeur doit en voir l'état à jour.
		unlock := e.lockRepo(p)
		err := gitops.Fetch(ctx, repo)
		unlock()
		if err != nil {
			e.logErr("mise à jour avant un conflit", err)
			return // nouvel essai à la lecture suivante
		}
		nt, ok := inCI(func(t store.Ticket) store.Ticket { return workflow.Conflict(t, p.DefaultBranch, s.HeadSHA) })
		back(store.ReturnConflit, nt, ok)
	case workflow.MergedOutside:
		e.finish(ctx, p, t)
	case workflow.Closed:
		inCI(workflow.ClosedOutside)
	case workflow.Stuck:
		inCI(workflow.StuckCI)
	}
}

// pollFailed counts a failed read of a pull request, and applies the failure of the integration after too many.
func (e *Engine) pollFailed(ctx context.Context, id int64, err error) {
	if ctx.Err() != nil {
		return
	}
	e.logErr("lecture de l'état de la PR", err)
	e.mu.Lock()
	e.pollErrors[id]++
	stop := e.pollErrors[id] >= maxPollErrors
	if stop {
		delete(e.pollErrors, id)
	}
	e.mu.Unlock()
	if !stop {
		return
	}
	retry := false
	_, applied := e.setTicket(id, func(t store.Ticket) (store.Ticket, bool) {
		if t.State != "ci" {
			return t, false
		}
		return failedIn(t, fmt.Sprintf("État de la PR illisible %d fois de suite : %v", maxPollErrors, err), &retry), true
	})
	e.noteRetry(id, retry, applied)
}

// discussionMessage lists the threads, review summaries and general comments just given to the Developer, each with
// its author.
func discussionMessage(t store.Ticket) string {
	var where []string
	summaries, comments := 0, 0
	for _, th := range t.Threads.List() {
		where = append(where, fmt.Sprintf("%s (%s)", th.Where, th.Messages[0].Author))
		switch {
		case th.Review:
			summaries++
		case th.Comment:
			comments++
		}
	}
	var what []string
	count := func(n int, one, many string) {
		if n > 1 {
			one = many
		}
		if n > 0 {
			what = append(what, fmt.Sprintf("%d %s", n, one))
		}
	}
	count(len(where)-summaries-comments, "fil", "fils")
	count(summaries, "synthèse de revue", "synthèses de revue")
	count(comments, "commentaire général", "commentaires généraux")
	// « transmis » agrees with the threads and the comments; summaries alone are feminine.
	given := "transmis"
	if summaries == len(where) {
		given = "transmise"
		if summaries > 1 {
			given = "transmises"
		}
	}
	list := what[len(what)-1]
	if len(what) > 1 {
		list = strings.Join(what[:len(what)-1], ", ") + " et " + list
	}
	return fmt.Sprintf("%s de la PR #%d %s au Développeur : %s.", list, t.PRNumber, given, strings.Join(where, ", "))
}

// rerunTimeout bounds a rerun request, which a normal stop of Newton does not cut.
const rerunTimeout = 30 * time.Second

// rerunCI asks once to run the failed checks of s again, without any agent. logs are those of this failure, read
// beforehand: red sends the ticket back with them when the rerun is impossible.
func (e *Engine) rerunCI(ctx context.Context, p store.Project, t store.Ticket, s forge.Status, logs string,
	red func(string) (store.Ticket, bool)) {
	// The commit is noted before asking: a hard stop in between can neither rerun twice nor block the ticket.
	nt, ok := e.setTicket(t.ID, func(x store.Ticket) (store.Ticket, bool) {
		if x.State != "ci" {
			return x, false
		}
		x.CIRerunSHA, x.CIRerunChecks = s.HeadSHA, ""
		return x, true
	})
	if !ok || nt.CIRerunSHA != s.HeadSHA {
		return // not written: asking now could ask again at every read
	}
	names := workflow.CISignature(s.Checks)
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rerunTimeout)
	defer cancel()
	if err := e.forgeOf(p).Rerun(rctx, e.repoDir(p), s.Checks); err != nil {
		// A warning only: an error would be copied, with the text of gh, into the technical journal.
		e.d.Log.Warn("relance de la CI impossible", "ticket", t.ID, "erreur", err)
		reason := fmt.Sprintf("GitHub a refusé la relance de : %s (droit manquant ou autre erreur).", names)
		var external forge.ExternalCheckError
		if errors.As(err, &external) {
			reason = fmt.Sprintf("Contrôle externe « %s » : Newton ne peut pas le relancer.", external.Name)
		}
		if _, ok := red(logs); ok {
			reason += " Retour au Développeur."
		}
		e.event(store.Event{Kind: store.EventRelanceCIImpossible, TicketID: t.ID, Message: reason})
		return
	}
	rerun := workflow.RerunChecks(s.Checks)
	e.setTicket(t.ID, func(x store.Ticket) (store.Ticket, bool) {
		if x.State != "ci" {
			return x, false
		}
		x.CIRerunChecks, x.CISince = rerun, e.d.Now().Unix()
		return x, true
	})
	e.event(store.Event{Kind: store.EventRelanceCI, TicketID: t.ID,
		Message: fmt.Sprintf("Contrôles en échec relancés : %s (commit %s).", names, shortSHA(s.HeadSHA))})
}

func forgetRerun(t store.Ticket) store.Ticket {
	t.CIRerunChecks = ""
	return t
}

func shortSHA(sha string) string { return sha[:min(7, len(sha))] }

// prStatus lit l'état de la PR d'un ticket. Une plateforme locale le lit par git : le clone est réservé.
func (e *Engine) prStatus(ctx context.Context, p store.Project, t store.Ticket) (forge.Status, error) {
	unlock := e.lockForge(p)
	defer unlock()
	return e.forgeOf(p).Status(ctx, e.repoDir(p), prOf(t), t.Branch, p.DefaultBranch)
}

// markNoCI sets or removes the « sans CI » mark of the project, writing only when it changes.
func (e *Engine) markNoCI(p store.Project, noCI bool) {
	if p.NoCI != noCI {
		e.logErr("marque « sans CI » du projet", e.d.Store.SetNoCI(p.ID, noCI))
	}
}

// merge merges the branch of a ticket whose CI is green (or absent), then ends the ticket. Local remotes only.
func (e *Engine) merge(ctx context.Context, m forge.Merger, p store.Project, t store.Ticket, s forge.Status, noCI bool) {
	claimed := false
	e.setTicket(t.ID, func(x store.Ticket) (store.Ticket, bool) {
		if x.State != "ci" || x.Paused {
			return x, false
		}
		x.State, claimed = "running", true
		return x, true
	})
	if !claimed {
		return
	}
	unlock := e.lockForge(p) // une plateforme locale fusionne par git
	err := m.Merge(ctx, e.repoDir(p), prOf(t), t.Branch, p.DefaultBranch, p.MergeMethod, s.HeadSHA, prTitle(t))
	unlock()
	if err != nil && ctx.Err() == nil {
		// Une erreur rendue ne prouve pas que la fusion n'a pas eu lieu (délai dépassé, coupure réseau) : on relit.
		if after, serr := e.prStatus(ctx, p, t); serr == nil && after.State == "MERGED" {
			err = nil
		}
	}
	if err != nil {
		retry := false
		_, applied := e.setTicket(t.ID, func(x store.Ticket) (store.Ticket, bool) {
			if x.State != "running" {
				return x, false
			}
			if ctx.Err() != nil {
				x.State = "idle"
				return x, true
			}
			return failedIn(x, err.Error(), &retry), true
		})
		e.noteRetry(t.ID, retry, applied)
		return
	}
	e.logErr("marque « sans CI » du projet", e.d.Store.SetNoCI(p.ID, noCI))
	e.finish(ctx, p, t)
}

// finish termine un ticket dont la PR est fusionnée, puis nettoie son espace de travail.
// Un nettoyage raté laisse la branche notée sur le ticket : il sera retenté plus tard.
func (e *Engine) finish(ctx context.Context, p store.Project, t store.Ticket) {
	e.setTicket(t.ID, func(x store.Ticket) (store.Ticket, bool) {
		branch := x.Branch
		x = workflow.Merged(x)
		x.Branch = branch
		if x.MergedAt == 0 {
			x.MergedAt = e.d.Now().Unix()
		}
		return x, true
	})
	t.Step = "termine"
	e.queueCleaning(t.ID)
	if p.IsNewton && e.d.Merged != nil {
		e.d.Merged()
	}
	e.logErr("nettoyage après fusion", e.cleanup(ctx, p, t))
}

// cleanup nettoie un ticket annulé ou terminé en deux parties indépendantes : la partie distante (fermer la PR
// encore ouverte, supprimer la branche distante), tentée maxCleanupTries fois au plus, puis la partie locale
// (worktree et branche locale), toujours tentée. La branche reste notée sur le ticket tant que tout n'est pas
// fait : c'est ce qui fait retenter. Après maxCleanupTries échecs distants, Newton abandonne la partie distante.
func (e *Engine) cleanup(ctx context.Context, p store.Project, t store.Ticket) error {
	if t.Branch == "" {
		e.forget(t.ID)
		return nil
	}
	var remoteErr error
	tried := t.CleanupTries < maxCleanupTries
	if tried {
		remoteErr = e.cleanRemote(ctx, p, t)
	}
	if ctx.Err() != nil {
		return ctx.Err() // Newton s'arrête : rien n'est compté, le nettoyage reprendra au redémarrage
	}
	unlock := e.lockRepo(p)
	localErr := e.removeWorkspace(p, t)
	unlock()
	if localErr != nil {
		localErr = fmt.Errorf("suppression du worktree : %w", localErr)
	}
	failedRemote := tried && remoteErr != nil
	giveUp := localErr == nil && (!tried || (failedRemote && t.CleanupTries+1 >= maxCleanupTries))
	_, err := e.d.Store.UpdateTicket(t.ID, func(x *store.Ticket) {
		if failedRemote {
			x.CleanupTries++
		}
		if localErr == nil && (giveUp || remoteErr == nil) {
			x.Branch = ""
		}
	})
	if giveUp {
		e.d.Log.Warn("Newton abandonne le nettoyage distant et n'essaie plus : la PR et la branche distante "+
			"restent peut-être sur GitHub", "ticket", t.ID, "pr", t.PRNumber, "branche", t.Branch, "erreur", remoteErr)
	}
	if localErr == nil && (giveUp || remoteErr == nil) {
		e.forget(t.ID)
	}
	return errors.Join(remoteErr, localErr, err)
}

// cleanRemote ferme la PR encore ouverte d'un ticket annulé, puis supprime sa branche distante. La première
// étape ratée arrête la suite ; chaque étape est sans effet si elle a déjà été faite.
func (e *Engine) cleanRemote(ctx context.Context, p store.Project, t store.Ticket) error {
	if t.PRNumber != 0 && t.Step != "termine" {
		f, repo := e.forgeOf(p), e.repoDir(p)
		unlock := e.lockForge(p)
		state, err := f.PRState(ctx, repo, prOf(t))
		if err != nil {
			unlock()
			return fmt.Errorf("état de la PR #%d : %w", t.PRNumber, err)
		}
		if state == "OPEN" {
			err = f.Close(ctx, repo, prOf(t))
		}
		unlock()
		if err != nil {
			return fmt.Errorf("fermeture de la PR #%d : %w", t.PRNumber, err)
		}
	}
	unlock := e.lockRepo(p)
	defer unlock()
	if err := gitops.DeleteRemoteBranch(ctx, e.repoDir(p), t.Branch); err != nil {
		return fmt.Errorf("suppression de la branche distante : %w", err)
	}
	return nil
}

// prBody is the description of the pull request: every pass of the spec, since a later one only holds what changed.
func prBody(spec []store.Pass) string {
	if len(spec) == 1 {
		return spec[0].Content
	}
	blocks := make([]string, len(spec))
	for i, p := range spec {
		blocks[i] = "# " + passTitle(p.Number) + "\n\n" + p.Content
	}
	return strings.Join(blocks, "\n\n")
}
