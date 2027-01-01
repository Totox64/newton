package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"newton/internal/agents"
	"newton/internal/gitops"
	"newton/internal/runner"
	"newton/internal/skill"
	"newton/internal/store"
	"newton/internal/workflow"
)

// resumePrompt est la consigne donnée à un agent dont l'exécution a été coupée par le quota.
const resumePrompt = "Reprends là où tu t'es arrêté."

// execute fait travailler un agent sur un ticket déjà pris (état "running"), puis applique son résultat.
func (e *Engine) execute(ctx context.Context, ticketID int64, sub store.Subscription) {
	st := e.d.Store
	// update applique une transition au ticket. fn ne doit pas appeler la base.
	update := func(fn func(store.Ticket) store.Ticket) store.Ticket {
		t, err := st.UpdateTicket(ticketID, func(x *store.Ticket) { *x = fn(*x) })
		e.logErr("mise à jour du ticket", err)
		return t
	}
	var lastRun int64 // dernière exécution lancée, pour relier la relance à l'échec
	// relaunched note au journal une relance automatique : le ticket est revenu « idle » après un échec.
	relaunched := func(t store.Ticket) {
		e.event(store.Event{Kind: store.EventRelance, TicketID: ticketID, RunID: lastRun, SubscriptionID: sub.ID,
			Message: fmt.Sprintf("Relance automatique de %s après un échec", agentLabel(t.Agent))})
	}
	fail := func(msg string) {
		retry := false
		t := update(func(t store.Ticket) store.Ticket {
			if ctx.Err() != nil {
				// Newton s'arrête ou le ticket est annulé : ce n'est pas un échec de l'agent.
				if lastRun != 0 {
					return workflow.Interrupted(t)
				}
				t.State = "idle"
				return t
			}
			t = workflow.Failed(t, msg)
			retry = t.State == "idle"
			return t
		})
		if retry {
			relaunched(t)
		}
	}
	// Filet : quoi qu'il arrive, un ticket ne reste pas « en cours » après la fin de son exécution.
	defer func() {
		if r := recover(); r != nil {
			retry := false
			t := update(func(t store.Ticket) store.Ticket {
				if t.State != "running" {
					return t
				}
				t = workflow.Failed(t, fmt.Sprintf("erreur interne : %v", r))
				retry = t.State == "idle"
				return t
			})
			if retry {
				relaunched(t)
			}
		}
	}()

	t, err := st.Ticket(ticketID)
	if err != nil {
		e.logErr("lecture du ticket à lancer", err)
		return
	}
	if t.Archived { // annulé entre le choix du ticket et son lancement
		update(func(t store.Ticket) store.Ticket { t.State = "idle"; return t })
		return
	}
	p, err := st.Project(t.ProjectID)
	if err != nil {
		fail("projet introuvable")
		return
	}
	wt := e.worktreeDir(p, t.ID)

	if t.Step == "backlog" {
		branch := gitops.BranchName(t.ID, t.Title)
		unlock := e.lockRepo(p)
		err := gitops.Fetch(ctx, e.repoDir(p))
		if err == nil {
			err = gitops.AddWorktree(ctx, e.repoDir(p), wt, branch, p.DefaultBranch)
		}
		unlock()
		if err != nil {
			fail(err.Error())
			return
		}
		if t, err = st.UpdateTicket(ticketID, func(x *store.Ticket) {
			*x = workflow.Start(*x)
			x.Branch = branch
		}); err != nil {
			e.logErr("entrée du ticket en spécification", err)
			return
		}
	}

	agent := t.Agent
	def, err := agents.Get(agent)
	if err != nil {
		fail(err.Error())
		return
	}
	configDir, err := e.ensureSubDir(sub.ID)
	if err != nil {
		fail(err.Error())
		return
	}
	ports, err := e.allocPorts(t.ID)
	if err != nil {
		fail(err.Error())
		return
	}
	t.PortBase = ports
	pieces := e.PiecesDir(t.ID)
	if err := os.MkdirAll(pieces, 0o755); err != nil {
		fail(err.Error())
		return
	}
	model := e.d.ModelFor(agent, t.Kind)
	if agent == "relecteur" && t.CIFix {
		model = agents.FixReviewModel
	}
	if err := agents.CheckModel(agent, model); err != nil {
		fail(err.Error())
		return
	}
	spec := runner.Spec{
		Binary: e.d.ClaudeBin, WorkDir: wt, ConfigDir: configDir, Token: sub.Token,
		Model: model, SystemPrompt: def.Prompt, Schema: agents.Schema, Tools: def.Tools,
		AddDirs: []string{pieces},
		Env: []string{"NEWTON_AGENT=" + agent, "NEWTON_TICKET=" + strconv.FormatInt(t.ID, 10),
			"NEWTON_PORTS=" + portRange(ports), e.agentPath(),
			"CLAUDE_CODE_PROMPT_CACHE_TTL=" + agents.CacheTTL(agent)},
	}
	// An architecture asked to change at the mockup stop has never been written: its run is a first one, so that the
	// measures do not count it as redone. StartRun reads the cause in the database.
	if agent == "architecte" && t.Cause == store.CauseChange {
		passes, err := st.Passes(t.ID)
		if err != nil {
			fail(err.Error())
			return
		}
		if len(passes["architecture"]) == 0 {
			if t, err = st.UpdateTicket(t.ID, func(x *store.Ticket) { x.Cause = store.CauseFirst }); err != nil {
				fail(err.Error())
				return
			}
		}
	}
	// Une reprise sous un autre abonnement peut être refusée par le CLI : un seul repli, en session neuve.
	var (
		run     store.Run
		res     runner.Result
		runErr  error
		outcome store.RunOutcome
		finish  func(status, msg string)
	)
	for fresh := false; ; fresh = true {
		switched, given, err := e.fillPrompt(ctx, &spec, p, t, sub, fresh)
		if err != nil {
			fail(err.Error())
			return
		}
		var origin int64 // abonnement sous lequel la session reprise a été coupée
		if switched {
			if last, ok, _ := st.LastRun(t.ID); ok {
				origin = last.SubscriptionID
			}
		}
		// Sur une reprise, le CLI rend le cumul de la session : il faut ce qui en était déjà compté.
		// Une session neuve (repli compris) ne déduit rien.
		before := 0.0
		if spec.Resume != "" {
			// La reprise désigne la session par son identifiant ou par le chemin de son transcript.
			if before, err = st.SessionCost(t.ID, strings.TrimSuffix(filepath.Base(spec.Resume), ".jsonl")); err != nil {
				fail(err.Error())
				return
			}
		}
		if run, err = st.StartRun(t.ID, sub.ID, agent, model); err != nil {
			fail(err.Error())
			return
		}
		lastRun = run.ID
		if len(given) > 0 {
			// A failure here gives the defects again to a later run: they are never lost.
			e.logErr("remise des défauts au Développeur", st.MarkFindingsSent(run.ID, given))
		}
		if switched {
			e.event(store.Event{Kind: store.EventBascule, RunID: run.ID, SubscriptionID: sub.ID,
				Message: fmt.Sprintf("Bascule de l'abonnement « %s » vers « %s » : la session est reprise", e.subName(origin), sub.Name)})
		}
		spec.Mark = e.mark(run.ID)
		if spec.Settings, err = e.settingsFile(); err != nil {
			e.logErr("clôture de l'exécution", e.closeRun(ctx, run, "failed", store.RunOutcome{Error: err.Error()}))
			e.settleTicketTmp(t.ID)
			fail(err.Error())
			return
		}
		slice := e.startQuota(run.ID)
		spec.TmpDir = e.prepareTmp(e.ticketTmp(t.ID))
		dockerEnv, stopDocker, err := e.dockerFor(run.ID, slice, spec.TmpDir)
		if err != nil {
			e.finishQuota(slice)
			e.logErr("clôture de l'exécution", e.closeRun(ctx, run, "failed", store.RunOutcome{Error: err.Error()}))
			e.settleTicketTmp(t.ID)
			fail(err.Error())
			return
		}
		runSpec := spec
		runSpec.Env = append(append([]string(nil), spec.Env...), dockerEnv...)
		runSpec.Wrap = e.d.Quota.WrapAgent(slice)
		runSpec.Waited = func() time.Duration { return e.measure.waited(spec.Mark) }
		runSpec.OnContext = func(tokens int64) { e.measure.setContext(spec.Mark, tokens) }
		e.logErr("socket de mesure des commandes", e.ensureMeasure())
		e.measure.register(spec.Mark, run.ID, slice, runInfo{ProjectID: p.ID, ProjectName: p.Name, TicketID: t.ID,
			Step: t.Step, Position: t.Position, Prio: t.Prio, Workdir: wt, ContextWarning: contextWarning(t)})
		res, runErr = e.runAgent(ctx, runSpec)
		e.measure.unregister(spec.Mark)
		stopDocker()
		oomKills := e.finishQuota(slice)
		if errors.Is(runErr, runner.ErrKilled) && oomKills > 0 {
			runErr = errors.New(e.memoryKillMessage())
		}
		e.recordQuota(sub.ID, res)
		outcome = store.RunOutcome{OOMKills: oomKills,
			SessionID: res.SessionID, DurationMS: res.DurationMS,
			CostUSD: ownCost(res.CostUSD, before), SessionCostUSD: res.CostUSD, CostKind: res.CostKind,
			InputTokens: res.Usage.Input, OutputTokens: res.Usage.Output,
			CacheReadTokens: res.Usage.CacheRead, CacheCreationTokens: res.Usage.CacheCreation,
		}
		finish = func(status, msg string) {
			outcome.Error = msg
			e.logErr("clôture de l'exécution", e.closeRun(ctx, run, status, outcome))
			// Before the ticket is "idle" again: its next run must not lose its files.
			e.settleTicketTmp(ticketID)
		}
		if switched && !fresh && refusedResume(ctx, res, runErr) {
			if cur, err := st.Ticket(ticketID); err == nil && !cur.Archived {
				msg := res.Text
				if runErr != nil {
					msg = runErr.Error()
				}
				if msg == "" {
					msg = "le CLI a refusé la reprise de la session"
				}
				finish("refused", msg)
				e.event(store.Event{Kind: store.EventRepliSessionNeuve, RunID: run.ID, SubscriptionID: sub.ID,
					Message: "Reprise de la session refusée par le CLI : l'exécution repart d'une session neuve"})
				update(func(t store.Ticket) store.Ticket { t.Motive = store.MotiveResume; return t })
				continue
			}
		}
		break
	}
	idle := func(t store.Ticket) store.Ticket {
		t.State = "idle"
		return t
	}

	// Ticket annulé pendant l'exécution : rien n'est écrit dans la fiche. L'annulation supprime son espace de travail.
	if cur, err := st.Ticket(ticketID); err == nil && cur.Archived {
		finish("interrupted", "")
		update(idle)
		return
	}

	switch {
	case errors.Is(runErr, runner.ErrCanceled):
		// Newton s'arrête : le ticket repartira au prochain démarrage.
		finish("interrupted", "")
		update(workflow.Interrupted)
	case runErr == nil && res.QuotaExhausted():
		// Quota atteint : ce n'est pas un échec. Rien ne démarre avant la réinitialisation.
		until := e.d.Now().Add(quotaRetry).Unix()
		if res.Quota != nil && res.Quota.ResetsAt > e.d.Now().Unix() {
			until = res.Quota.ResetsAt
		}
		e.logErr("pause de quota", e.pauseSub(sub, until, run.ID))
		finish("quota", res.Text)
		update(workflow.Interrupted)
	case runErr != nil:
		finish("failed", runErr.Error())
		fail(runErr.Error())
	case res.IsError:
		msg := res.Text
		if msg == "" {
			msg = "le CLI a signalé une erreur sans message"
		}
		finish("failed", msg)
		fail(msg)
	default:
		e.applyOutcome(ctx, p, t, agent, run.ID, res, &outcome, finish, fail, update)
	}
}

// ownCost rend le coût propre d'une exécution à partir du cumul rendu par le CLI et de celui déjà compté pour
// sa session. Un cumul ne peut pas baisser : plus petit, il ne contient pas les exécutions précédentes.
func ownCost(total, before float64) float64 {
	if total < before {
		return total
	}
	return total - before
}

// applyOutcome applique le résultat structuré rendu par l'agent.
func (e *Engine) applyOutcome(ctx context.Context, p store.Project, t store.Ticket, agent string, runID int64, res runner.Result,
	outcome *store.RunOutcome, finish func(status, msg string), fail func(string), update func(func(store.Ticket) store.Ticket) store.Ticket) {
	st := e.d.Store
	ticketID := t.ID
	o, err := parseOutcome(res.Structured)
	if err != nil {
		err = fmt.Errorf("%w : %v", workflow.ErrBadOutcome, err)
	} else {
		err = workflow.Check(agent, o)
	}
	var reviewed, tested string // commit covered by this review or recette pass
	if err == nil && agent == "relecteur" && o.Status == "done" {
		// Chaque test existant modifié ou supprimé doit être justifié dans la revue.
		var tests []string
		if tests, err = e.touchedTests(ctx, p, t); err == nil {
			if missing := unjustified(tests, o.Section); len(missing) > 0 {
				err = fmt.Errorf("%w : la revue ne justifie pas la modification de : %s", workflow.ErrBadOutcome, strings.Join(missing, ", "))
			}
		}
		if err == nil {
			reviewed, err = gitops.Head(ctx, e.worktreeDir(p, t.ID))
		}
	}
	if err == nil && agent == "testeur" && o.Status == "done" {
		tested, err = gitops.Head(ctx, e.worktreeDir(p, t.ID))
	}
	// Après le Développeur : des fichiers de CI modifiés arrêtent le ticket, même en autonome,
	// tant que l'utilisateur n'a pas autorisé ce contenu précis.
	// A first realisation may take several runs: the CI files are only checked once the last step of the architecture
	// is done, and its runs all write the same pass.
	_, _, first := workflow.StepRange(t)
	first = first && agent == "developpeur"
	lastStep := 0
	if err == nil && first && o.Status == "done" {
		lastStep, err = workflow.LastStep(t, o)
	}
	var ciHash, ciFiles string
	if err == nil && agent == "developpeur" && o.Status == "done" && (!first || lastStep == t.StepsTotal) {
		ciHash, ciFiles, err = e.ciCheck(ctx, p, t)
	}
	var threads store.ReviewThreads // with the replies of the Developer
	if err == nil && agent == "developpeur" && o.Status == "done" {
		threads, err = workflow.TakeReplies(t, o.Replies)
	}
	if err != nil {
		finish("failed", err.Error())
		fail(err.Error())
		return
	}
	if o.Status == "question" {
		if _, err := st.AskQuestions(ticketID, runID, o.Questions); err != nil {
			finish("failed", err.Error())
			fail(err.Error())
			return
		}
		finish("question", "")
		update(func(t store.Ticket) store.Ticket {
			t.State = "question"
			return t
		})
		return
	}
	outcome.Verdict = o.Verdict
	if agent == "testeur" && strings.TrimSpace(o.LaunchSheet) != "" {
		e.logErr("fiche de lancement corrigée par le Testeur", st.CorrectLaunch(p.ID, strings.TrimSpace(o.LaunchSheet)))
	}
	if err := st.PutPart(ticketID, workflow.PartOf(agent), o.Section, first, e.cleanFindings(runID, o.Findings)); err != nil {
		finish("failed", err.Error())
		fail(err.Error())
		return
	}
	finish("done", "")
	// Le réglage du projet est relu à cet instant : il a pu changer pendant l'exécution.
	if fresh, err := st.Project(p.ID); err == nil {
		p = fresh
	} else {
		e.logErr("relecture du projet", err)
	}
	sentBack := false // for a defect the user chose to have fixed in the ticket, whatever the verdict
	after := update(func(t store.Ticket) store.Ticket {
		if agent == "developpeur" {
			t.Threads = threads
		}
		t = workflow.Done(t, o, workflow.Autonomous(t, p))
		if reviewed != "" {
			t.ReviewedSHA = reviewed
		}
		if tested != "" {
			t.TestedSHA = tested
		}
		// In the same write as the change of step. The CI files are checked again after that Developer run.
		if next, ok := workflow.TakeFindings(t); ok {
			sentBack = true
			return next
		}
		if ciFiles != "" && ciHash != t.CIApproved {
			t = workflow.StopForCIFiles(t, ciHash, ciFiles)
		}
		return t
	})
	// Un retour vers le Développeur est daté.
	if sentBack {
		e.returnForFindings(ticketID)
	} else if (agent == "relecteur" || agent == "testeur") && o.Verdict == "retour" && after.Agent == "developpeur" {
		e.logErr("enregistrement du retour", st.AddReturn(ticketID, agent, runID))
	}
}

// cleanFindings trims the reported defects and cuts them to the bounds of a ticket, so that each one can become a
// ticket. A defect without a title or a description is dropped: it is not worth a whole new run.
func (e *Engine) cleanFindings(runID int64, found []store.Finding) []store.Finding {
	var out []store.Finding
	for _, f := range found {
		f.Title = truncate(strings.Join(strings.Fields(f.Title), " "), store.MaxTitle)
		f.Description = truncate(strings.TrimSpace(strings.ReplaceAll(f.Description, "\r\n", "\n")), store.MaxDescription)
		if f.Title == "" || f.Description == "" {
			e.d.Log.Warn("défaut signalé sans titre ou sans description, ignoré", "execution", runID)
			continue
		}
		out = append(out, f)
	}
	return out
}

// truncate keeps the first n characters of s.
func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// sessionID : un identifiant de session est un nom simple, jamais un motif de recherche ni un chemin.
var sessionID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// transcript cherche le transcript d'une session sous <données>/subs/*/projects/*/. Le CLI le garde dans le dossier
// de l'abonnement où la session est née, même après une reprise sous un autre. prefer est l'abonnement à privilégier
// si plusieurs dossiers en ont un. Rend le chemin et l'abonnement propriétaire.
func (e *Engine) transcript(session string, prefer int64) (path string, subID int64, ok bool) {
	if !sessionID.MatchString(session) {
		return "", 0, false
	}
	matches, err := filepath.Glob(filepath.Join(e.d.DataDir, "subs", "*", "projects", "*", session+".jsonl"))
	if err != nil {
		return "", 0, false
	}
	for _, m := range matches {
		id, err := strconv.ParseInt(filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(m)))), 10, 64)
		if err != nil {
			continue
		}
		if !ok || id == prefer {
			path, subID, ok = m, id, true
		}
	}
	return path, subID, ok
}

// refusedResume dit si une reprise sous un autre abonnement s'est terminée par une erreur du CLI qui n'est ni
// un quota atteint ni un arrêt voulu.
func refusedResume(ctx context.Context, res runner.Result, runErr error) bool {
	if errors.Is(runErr, runner.ErrCanceled) || ctx.Err() != nil {
		return false
	}
	if runErr != nil {
		return true
	}
	return res.IsError && !res.QuotaExhausted()
}

// fillPrompt choisit entre reprendre la session précédente de l'agent et partir d'une consigne neuve.
// Une session coupée par le quota reprend sur l'abonnement choisi : par identifiant si son transcript est dans le
// dossier de cet abonnement, par le chemin du transcript avec --allow-account-switch s'il est dans celui d'un autre
// (switched). Sans transcript sous un autre abonnement, ou si fresh est vrai, la consigne est complète.
// given are the defects to fix in the ticket which the prompt hands to the Developer.
func (e *Engine) fillPrompt(ctx context.Context, spec *runner.Spec, p store.Project, t store.Ticket, sub store.Subscription, fresh bool) (switched bool, given []int64, err error) {
	st := e.d.Store
	// Written before a resumed session too: it reads the tickets as they are now.
	ticketsFile, err := e.writeTicketsFile(t)
	if err != nil {
		return false, nil, err
	}
	reportedFile, err := e.writeReportedFile(t)
	if err != nil {
		return false, nil, err
	}
	if last, ok, err := st.LastRun(t.ID); err != nil {
		return false, nil, err
	} else if ok && !fresh && last.Agent == t.Agent && last.SessionID != "" {
		switch last.Status {
		case "question":
			// L'agent attendait des réponses : on les lui donne dans sa session, si l'abonnement est le même.
			asked, err := st.QuestionsByRun(last.ID)
			if err != nil {
				return false, nil, err
			}
			if answers, ok := answerPrompt(asked); ok && last.SubscriptionID == sub.ID {
				spec.Resume, spec.Prompt = last.SessionID, answers
				given, err = e.addNewFindings(spec, t)
				return false, given, err
			}
		case "quota":
			path, owner, found := e.transcript(last.SessionID, sub.ID)
			switch {
			case found && owner != sub.ID:
				spec.Resume, spec.Prompt, spec.AllowAccountSwitch = path, resumePrompt, true
				given, err = e.addNewFindings(spec, t)
				return true, given, err
			case found || last.SubscriptionID == sub.ID:
				spec.Resume, spec.Prompt, spec.AllowAccountSwitch = last.SessionID, resumePrompt, false
				given, err = e.addNewFindings(spec, t)
				return false, given, err
			}
		}
	}
	spec.Resume, spec.AllowAccountSwitch = "", false
	sections, err := st.Sections(t.ID)
	if err != nil {
		return false, nil, err
	}
	passes, err := st.Passes(t.ID)
	if err != nil {
		return false, nil, err
	}
	qa, err := st.AnsweredQuestions(t.ID)
	if err != nil {
		return false, nil, err
	}
	b := Brief{Project: p, Ticket: t, Agent: t.Agent, Sections: sections, Passes: passes, QA: qa, PiecesDir: e.PiecesDir(t.ID),
		TicketsFile: ticketsFile, NoOtherTicket: ticketsFile == "",
		ReportedFile: reportedFile,
		LaunchSheet:  p.LaunchSheet, UserPiecesDir: e.UserPiecesDir(t.ID), UserPieces: ListUserPieces(e.UserPiecesDir(t.ID))}
	if t.Agent == "relecteur" {
		if b.TouchedTests, err = e.touchedTests(ctx, p, t); err != nil {
			return false, nil, err
		}
		if t.CIFix {
			b.FixBase = t.FixBase
			changes, err := gitops.ChangedFiles(ctx, e.worktreeDir(p, t.ID), "origin/"+p.DefaultBranch)
			if err != nil {
				return false, nil, err
			}
			for _, c := range changes {
				b.FixFiles = append(b.FixFiles, c.Path)
				if c.OldPath != "" {
					b.FixFiles = append(b.FixFiles, c.OldPath)
				}
			}
		} else if t.ReviewedSHA != "" {
			if err := e.limitReview(ctx, &b, p, t); err != nil {
				return false, nil, err
			}
		}
	}
	if t.Agent == "testeur" && t.TestedSHA != "" {
		if err := e.limitRecette(ctx, &b, p, t); err != nil {
			return false, nil, err
		}
	}
	if t.CIFix {
		// A ticket only reaches the integration after an "ok": a "retour" here was given on this fix.
		verdict, err := st.LastVerdict(t.ID, "relecteur")
		if err != nil {
			return false, nil, err
		}
		b.FixReturned = verdict == "retour"
		if b.SheetFile, err = e.writeSheetFile(t.ID, b); err != nil {
			return false, nil, err
		}
	}
	switch t.Agent {
	case "developpeur":
		if b.Findings, err = st.FindingsToSend(t.ID); err != nil {
			return false, nil, err
		}
		given = findingIDs(b.Findings)
	case "relecteur", "testeur":
		found, err := st.Findings(t.ID)
		if err != nil {
			return false, nil, err
		}
		b.Findings = slices.DeleteFunc(found, func(f store.Finding) bool { return !f.Here })
	}
	// Only on a new brief: a resumed session keeps the skill it received. No state of the skill stops the ticket.
	if t.Agent == "designer" {
		b.SkillState = skill.Missing
		if e.d.DesignSkill != nil {
			b.Skill, b.SkillState = e.d.DesignSkill()
		}
	}
	spec.Prompt = BuildPrompt(b)
	return false, given, nil
}

// addNewFindings adds to the prompt of a resumed Developer session the defects to fix which no run received yet: the
// session does not know them. It returns them.
func (e *Engine) addNewFindings(spec *runner.Spec, t store.Ticket) ([]int64, error) {
	if t.Agent != "developpeur" {
		return nil, nil
	}
	found, err := e.d.Store.FindingsToSend(t.ID)
	if err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(f store.Finding) bool { return f.Sent })
	if len(found) == 0 {
		return nil, nil
	}
	var s strings.Builder
	writeFindings(&s, Brief{Agent: t.Agent, Findings: found})
	spec.Prompt += "\n" + s.String()
	return findingIDs(found), nil
}

func findingIDs(found []store.Finding) []int64 {
	var ids []int64
	for _, f := range found {
		ids = append(ids, f.ID)
	}
	return ids
}

// limitReview limits the review to what changed since the previous pass, if the reviewed commit is still in the
// branch; otherwise it leaves the brief asking for the whole diff.
func (e *Engine) limitReview(ctx context.Context, b *Brief, p store.Project, t store.Ticket) error {
	wt := e.worktreeDir(p, t.ID)
	if ok, err := gitops.IsAncestor(ctx, wt, t.ReviewedSHA); err != nil || !ok {
		return err
	}
	// A "retour" verdict comes from the Reviewer itself; after "ok" the ticket went to the Tester, who returned it.
	verdict, err := e.d.Store.LastVerdict(t.ID, "relecteur")
	if err != nil {
		return err
	}
	changed, err := gitops.ChangedSince(ctx, wt, t.ReviewedSHA, "origin/"+p.DefaultBranch)
	if err != nil {
		return err
	}
	b.ReviewBase, b.ReviewUnchanged, b.ReviewAfter = t.ReviewedSHA, !changed, "relecteur"
	switch {
	case t.HeldAgent == "testeur":
		b.ReviewAfter = "conflit"
	case verdict == "ok":
		b.ReviewAfter = "testeur"
	}
	return nil
}

// limitRecette limits the recette to what the fix can have changed, if the tested commit is still in the branch;
// otherwise it leaves the brief asking for every criterion. A known commit means the Tester returned the ticket: after
// its "ok", only a user send back brings the ticket back to it, and that erases the commit.
func (e *Engine) limitRecette(ctx context.Context, b *Brief, p store.Project, t store.Ticket) error {
	wt := e.worktreeDir(p, t.ID)
	if ok, err := gitops.IsAncestor(ctx, wt, t.TestedSHA); err != nil || !ok {
		return err
	}
	changed, err := gitops.DiffersFrom(ctx, wt, t.TestedSHA)
	if err != nil {
		return err
	}
	b.RecetteBase, b.RecetteUnchanged = t.TestedSHA, !changed
	return nil
}

// removeWorkspace supprime le worktree et la branche d'un ticket, s'il en a.
func (e *Engine) removeWorkspace(p store.Project, t store.Ticket) error {
	if t.Branch == "" {
		return nil
	}
	// Contexte neuf : celui de l'exécution est déjà annulé quand on nettoie après elle.
	return gitops.RemoveWorktree(context.Background(), e.repoDir(p), e.worktreeDir(p, t.ID), t.Branch)
}
