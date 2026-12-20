// Package engine fait avancer les tickets en lançant les agents.
package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"newton/internal/agents"
	"newton/internal/gitops"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/workflow"
)

// ErrBusy : le ticket n'est pas dans un état qui permet l'action demandée.
var ErrBusy = errors.New("ticket déjà en cours ou non disponible")

// RunFunc lance une exécution du CLI et attend son résultat.
type RunFunc func(context.Context, runner.Spec) (runner.Result, error)

// Deps regroupe ce dont le moteur a besoin.
type Deps struct {
	Store     *store.Store
	DataDir   string
	ClaudeBin string
	Run       RunFunc
}

// Engine lance les agents et applique leurs résultats.
type Engine struct{ d Deps }

// New construit le moteur.
func New(d Deps) *Engine { return &Engine{d: d} }

func (e *Engine) subDir(id int64) string {
	return filepath.Join(e.d.DataDir, "subs", strconv.FormatInt(id, 10))
}
func (e *Engine) repoDir(p store.Project) string { return filepath.Join(e.d.DataDir, "repos", p.Name) }
func (e *Engine) worktreeDir(p store.Project, ticketID int64) string {
	return filepath.Join(e.d.DataDir, "worktrees", p.Name, strconv.FormatInt(ticketID, 10))
}

// ensureSubDir crée le dossier de configuration de l'abonnement, lisible par l'utilisateur seul.
func (e *Engine) ensureSubDir(id int64) (string, error) {
	dir := e.subDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, os.Chmod(dir, 0o700)
}

// fail met le ticket en échec avec un message, en gardant son étape et sa branche.
func (e *Engine) fail(t store.Ticket, msg string) error {
	return e.d.Store.SetTicket(t.ID, t.Step, "failed", t.Branch, msg)
}

// Start lance l'Analyste sur un ticket et attend la fin de l'exécution.
// Renvoie ErrBusy si le ticket n'est ni en attente ni en échec.
func (e *Engine) Start(ctx context.Context, ticketID int64) error {
	st := e.d.Store
	ok, err := st.Claim(ticketID, "idle", "failed")
	if err != nil {
		return err
	}
	if !ok {
		return ErrBusy
	}
	t, err := st.Ticket(ticketID)
	if err != nil {
		return err
	}
	p, err := st.Project(t.ProjectID)
	if err != nil {
		return e.fail(t, "projet introuvable")
	}
	subs, err := st.Subscriptions()
	if err != nil {
		return e.fail(t, err.Error())
	}
	if len(subs) == 0 {
		return e.fail(t, "aucun abonnement configuré")
	}
	sub := subs[0]
	configDir, err := e.ensureSubDir(sub.ID)
	if err != nil {
		return e.fail(t, err.Error())
	}

	branch, wt := gitops.BranchName(t.ID, t.Title), e.worktreeDir(p, t.ID)
	if err := gitops.Fetch(ctx, e.repoDir(p)); err != nil {
		return e.fail(t, err.Error())
	}
	if err := gitops.AddWorktree(ctx, e.repoDir(p), wt, branch, p.DefaultBranch); err != nil {
		return e.fail(t, err.Error())
	}
	t.Step, t.Branch = "specification", branch
	if err := st.SetTicket(t.ID, t.Step, "running", t.Branch, ""); err != nil {
		return err
	}

	def, err := agents.Get("analyste")
	if err != nil {
		return e.fail(t, err.Error())
	}
	model := agents.DefaultModel(def.Name, t.Kind)
	run, err := st.StartRun(t.ID, sub.ID, def.Name, model)
	if err != nil {
		return e.fail(t, err.Error())
	}
	res, runErr := e.d.Run(ctx, runner.Spec{
		Binary: e.d.ClaudeBin, WorkDir: wt, ConfigDir: configDir, Token: sub.Token,
		Model: model, Prompt: BuildPrompt(Brief{Project: p, Ticket: t, Agent: def.Name}), SystemPrompt: def.Prompt, Schema: agents.Schema, Tools: def.Tools,
	})
	return e.apply(t, run, def, res, runErr)
}

// Answer transmet la réponse de l'utilisateur à l'agent qui a posé la question, en reprenant sa session.
// Renvoie ErrBusy si le ticket n'attend pas de réponse.
func (e *Engine) Answer(ctx context.Context, ticketID int64, answer string) error {
	st := e.d.Store
	ok, err := st.Claim(ticketID, "question")
	if err != nil {
		return err
	}
	if !ok {
		return ErrBusy
	}
	t, err := st.Ticket(ticketID)
	if err != nil {
		return err
	}
	q, open, err := st.OpenQuestion(ticketID)
	if err != nil || !open {
		return e.fail(t, "aucune question ouverte sur ce ticket")
	}
	prev, err := st.Run(q.RunID)
	if err != nil || prev.SessionID == "" {
		return e.fail(t, "session de l'agent introuvable, relance le ticket")
	}
	p, err := st.Project(t.ProjectID)
	if err != nil {
		return e.fail(t, "projet introuvable")
	}
	sub, err := st.Subscription(prev.SubscriptionID)
	if err != nil {
		return e.fail(t, "abonnement de la session introuvable")
	}
	configDir, err := e.ensureSubDir(sub.ID)
	if err != nil {
		return e.fail(t, err.Error())
	}
	def, err := agents.Get(prev.Agent)
	if err != nil {
		return e.fail(t, err.Error())
	}
	if err := st.AnswerQuestion(q.ID, answer); err != nil {
		return e.fail(t, err.Error())
	}
	run, err := st.StartRun(t.ID, sub.ID, prev.Agent, prev.Model)
	if err != nil {
		return e.fail(t, err.Error())
	}
	res, runErr := e.d.Run(ctx, runner.Spec{
		Binary: e.d.ClaudeBin, WorkDir: e.worktreeDir(p, t.ID), ConfigDir: configDir, Token: sub.Token,
		Model: prev.Model, Prompt: answer, SystemPrompt: def.Prompt, Schema: agents.Schema, Tools: def.Tools,
		Resume: prev.SessionID,
	})
	return e.apply(t, run, def, res, runErr)
}

// apply enregistre ce qu'une exécution a rendu : quota, mesures, puis fiche ou question ou échec.
func (e *Engine) apply(t store.Ticket, run store.Run, def agents.Def, res runner.Result, runErr error) error {
	st := e.d.Store
	e.recordQuota(run.SubscriptionID, res)
	out := store.RunOutcome{
		SessionID: res.SessionID, DurationMS: res.DurationMS, CostUSD: res.CostUSD,
		InputTokens: res.Usage.Input, OutputTokens: res.Usage.Output,
		CacheReadTokens: res.Usage.CacheRead, CacheCreationTokens: res.Usage.CacheCreation,
	}
	failRun := func(msg string) error {
		out.Error = msg
		return errors.Join(st.FinishRun(run.ID, "failed", out), e.fail(t, msg))
	}
	if runErr != nil {
		return failRun(runErr.Error())
	}
	if res.IsError {
		msg := res.Text
		if msg == "" {
			msg = "le CLI a signalé une erreur sans message"
		}
		return failRun(msg)
	}
	o, err := parseOutcome(res.Structured)
	if err != nil {
		return failRun("résultat de l'agent invalide : " + err.Error())
	}
	if err := workflow.Check(def.Name, o); err != nil {
		return failRun(err.Error())
	}
	if o.Status == "question" {
		if _, err := st.AskQuestion(t.ID, run.ID, o.Question); err != nil {
			return failRun(err.Error())
		}
		return errors.Join(st.FinishRun(run.ID, "question", out), st.SetTicket(t.ID, t.Step, "question", t.Branch, ""))
	}
	if err := st.PutSection(t.ID, def.Part, o.Section); err != nil {
		return failRun(err.Error())
	}
	return errors.Join(st.FinishRun(run.ID, "done", out), st.SetTicket(t.ID, t.Step, "done", t.Branch, ""))
}

func (e *Engine) recordQuota(subscriptionID int64, res runner.Result) {
	if res.Quota == nil {
		return
	}
	e.d.Store.UpdateQuota(subscriptionID, store.QuotaUpdate{
		Status:       res.Quota.Status,
		FiveHourUtil: res.Quota.FiveHour.Utilization, FiveHourResetsAt: res.Quota.FiveHour.ResetsAt,
		SevenDayUtil: res.Quota.SevenDay.Utilization, SevenDayResetsAt: res.Quota.SevenDay.ResetsAt,
	})
}

// Recover remet en état les tickets dont l'exécution a été coupée par un arrêt de Newton.
func (e *Engine) Recover() error {
	_, err := e.d.Store.InterruptRunning()
	return err
}

// TestSubscription vérifie qu'un abonnement fonctionne par une exécution minimale, hors de tout ticket.
func (e *Engine) TestSubscription(ctx context.Context, subscriptionID int64) (runner.Result, error) {
	sub, err := e.d.Store.Subscription(subscriptionID)
	if err != nil {
		return runner.Result{}, err
	}
	configDir, err := e.ensureSubDir(sub.ID)
	if err != nil {
		return runner.Result{}, err
	}
	workDir, err := os.MkdirTemp("", "newton-essai-*")
	if err != nil {
		return runner.Result{}, fmt.Errorf("dossier temporaire : %w", err)
	}
	defer os.RemoveAll(workDir)
	res, err := e.d.Run(ctx, runner.Spec{
		Binary: e.d.ClaudeBin, WorkDir: workDir, ConfigDir: configDir, Token: sub.Token,
		Model: "haiku", Prompt: "Réponds seulement OK", Timeout: 2 * time.Minute,
	})
	e.recordQuota(sub.ID, res)
	return res, err
}
