package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"newton/internal/agents"
	"newton/internal/gitops"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/workflow"
)

// resumePrompt est la consigne donnée à un agent dont l'exécution a été coupée par le quota.
const resumePrompt = "Reprends là où tu t'es arrêté."

// execute fait travailler un agent sur un ticket déjà pris (état "running"), puis applique son résultat.
func (e *Engine) execute(ctx context.Context, ticketID int64, sub store.Subscription) {
	st := e.d.Store
	// update applique une transition au ticket. fn ne doit pas appeler la base.
	update := func(fn func(store.Ticket) store.Ticket) {
		_, err := st.UpdateTicket(ticketID, func(x *store.Ticket) { *x = fn(*x) })
		e.logErr("mise à jour du ticket", err)
	}
	fail := func(msg string) {
		update(func(t store.Ticket) store.Ticket {
			if ctx.Err() != nil {
				// Newton s'arrête ou le ticket est annulé : ce n'est pas un échec de l'agent.
				t.State = "idle"
				return t
			}
			return workflow.Failed(t, msg)
		})
	}
	// Filet : quoi qu'il arrive, un ticket ne reste pas « en cours » après la fin de son exécution.
	defer func() {
		if r := recover(); r != nil {
			update(func(t store.Ticket) store.Ticket {
				if t.State != "running" {
					return t
				}
				return workflow.Failed(t, fmt.Sprintf("erreur interne : %v", r))
			})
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
	if err := agents.CheckModel(agent, model); err != nil {
		fail(err.Error())
		return
	}
	spec := runner.Spec{
		Binary: e.d.ClaudeBin, WorkDir: wt, ConfigDir: configDir, Token: sub.Token,
		Model: model, SystemPrompt: def.Prompt, Schema: agents.Schema, Tools: def.Tools,
		AddDirs: []string{pieces},
		Env: []string{"NEWTON_AGENT=" + agent, "NEWTON_TICKET=" + strconv.FormatInt(t.ID, 10),
			"NEWTON_PORTS=" + portRange(ports)},
	}
	if err := e.fillPrompt(ctx, &spec, p, t, sub.ID); err != nil {
		fail(err.Error())
		return
	}

	run, err := st.StartRun(t.ID, sub.ID, agent, model)
	if err != nil {
		fail(err.Error())
		return
	}
	spec.Mark = e.mark(run.ID)
	if spec.Settings, err = e.settingsFile(); err != nil {
		e.logErr("clôture de l'exécution", st.FinishRun(run.ID, "failed", store.RunOutcome{Error: err.Error()}))
		fail(err.Error())
		return
	}
	dockerEnv, stopDocker, err := e.dockerFor(run.ID)
	if err != nil {
		e.logErr("clôture de l'exécution", st.FinishRun(run.ID, "failed", store.RunOutcome{Error: err.Error()}))
		fail(err.Error())
		return
	}
	defer stopDocker()
	spec.Env = append(spec.Env, dockerEnv...)
	res, runErr := e.d.Run(ctx, spec)
	e.recordQuota(sub.ID, res)
	outcome := store.RunOutcome{
		SessionID: res.SessionID, DurationMS: res.DurationMS, CostUSD: res.CostUSD,
		InputTokens: res.Usage.Input, OutputTokens: res.Usage.Output,
		CacheReadTokens: res.Usage.CacheRead, CacheCreationTokens: res.Usage.CacheCreation,
	}
	finish := func(status, msg string) {
		outcome.Error = msg
		e.logErr("clôture de l'exécution", st.FinishRun(run.ID, status, outcome))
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
		update(idle)
	case runErr == nil && res.QuotaExhausted():
		// Quota atteint : ce n'est pas un échec. Rien ne démarre avant la réinitialisation.
		until := e.d.Now().Add(quotaRetry).Unix()
		if res.Quota != nil && res.Quota.ResetsAt > e.d.Now().Unix() {
			until = res.Quota.ResetsAt
		}
		e.logErr("pause de quota", st.SetExhaustedUntil(sub.ID, until))
		finish("quota", res.Text)
		update(idle)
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

// applyOutcome applique le résultat structuré rendu par l'agent.
func (e *Engine) applyOutcome(ctx context.Context, p store.Project, t store.Ticket, agent string, runID int64, res runner.Result,
	outcome *store.RunOutcome, finish func(status, msg string), fail func(string), update func(func(store.Ticket) store.Ticket)) {
	st := e.d.Store
	ticketID := t.ID
	o, err := parseOutcome(res.Structured)
	if err != nil {
		err = fmt.Errorf("%w : %v", workflow.ErrBadOutcome, err)
	} else {
		err = workflow.Check(agent, o)
	}
	if err == nil && agent == "relecteur" && o.Status == "done" {
		// Chaque test existant modifié ou supprimé doit être justifié dans la revue.
		var tests []string
		if tests, err = e.touchedTests(ctx, p, t); err == nil {
			if missing := unjustified(tests, o.Section); len(missing) > 0 {
				err = fmt.Errorf("%w : la revue ne justifie pas la modification de : %s", workflow.ErrBadOutcome, strings.Join(missing, ", "))
			}
		}
	}
	// Après le Développeur : des fichiers de CI modifiés arrêtent le ticket, même en autonome,
	// tant que l'utilisateur n'a pas autorisé ce contenu précis.
	var ciHash, ciFiles string
	if err == nil && agent == "developpeur" && o.Status == "done" {
		ciHash, ciFiles, err = e.ciCheck(ctx, p, t)
	}
	if err != nil {
		finish("failed", err.Error())
		fail(err.Error())
		return
	}
	if o.Status == "question" {
		if _, err := st.AskQuestion(ticketID, runID, o.Question); err != nil {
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
	if err := st.PutSection(ticketID, workflow.PartOf(agent), o.Section); err != nil {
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
	update(func(t store.Ticket) store.Ticket {
		t = workflow.Done(t, o, workflow.Autonomous(t, p))
		if ciFiles != "" && ciHash != t.CIApproved {
			t = workflow.StopForCIFiles(t, ciHash, ciFiles)
		}
		return t
	})
}

// fillPrompt choisit entre reprendre la session précédente de l'agent et partir d'une consigne neuve.
// Une session n'existe que dans le dossier de configuration de son abonnement : on ne la reprend que sur lui.
func (e *Engine) fillPrompt(ctx context.Context, spec *runner.Spec, p store.Project, t store.Ticket, subID int64) error {
	st := e.d.Store
	if last, ok, err := st.LastRun(t.ID); err != nil {
		return err
	} else if ok && last.Agent == t.Agent && last.SessionID != "" && last.SubscriptionID == subID {
		switch last.Status {
		case "question":
			// L'agent attendait une réponse : on la lui donne dans sa session.
			if q, found, _ := st.QuestionByRun(last.ID); found && q.Answer != "" {
				spec.Resume, spec.Prompt = last.SessionID, q.Answer
				return nil
			}
		case "quota":
			spec.Resume, spec.Prompt = last.SessionID, resumePrompt
			return nil
		}
	}
	sections, err := st.Sections(t.ID)
	if err != nil {
		return err
	}
	qa, err := st.AnsweredQuestions(t.ID)
	if err != nil {
		return err
	}
	b := Brief{Project: p, Ticket: t, Agent: t.Agent, Sections: sections, QA: qa, PiecesDir: e.PiecesDir(t.ID),
		LaunchSheet: p.LaunchSheet}
	if t.Agent == "relecteur" {
		if b.TouchedTests, err = e.touchedTests(ctx, p, t); err != nil {
			return err
		}
		if t.CIFix {
			b.FixBase = t.FixBase
			changes, err := gitops.ChangedFiles(ctx, e.worktreeDir(p, t.ID), "origin/"+p.DefaultBranch)
			if err != nil {
				return err
			}
			for _, c := range changes {
				b.FixFiles = append(b.FixFiles, c.Path)
				if c.OldPath != "" {
					b.FixFiles = append(b.FixFiles, c.OldPath)
				}
			}
		}
	}
	spec.Prompt = BuildPrompt(b)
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
