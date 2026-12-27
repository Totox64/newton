package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"newton/internal/agents"
	"newton/internal/gitops"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/workflow"
)

// Une exécution au niveau d'un projet (Éclaireur, Auditeur) : sans ticket, dans un worktree détaché sur la
// branche principale, supprimé ensuite.

// projectStatus est la fin d'une exécution de projet.
type projectStatus int

const (
	projectDone        projectStatus = iota
	projectInterrupted               // arrêt de Newton : ni échec ni relance
	projectQuota                     // coupée par le quota : l'abonnement est en pause
	projectFailed
)

type projectSpec struct {
	agent  string
	dir    string // dossier de travail
	prompt string
	schema string
	env    []string // variables propres à l'agent
	// started est appelé une fois l'exécution enregistrée (nil : rien).
	started func(store.Run) error
	// prepare, s'il est là, complète l'exécution juste avant son lancement, avec sa plage de ports. stop est appelé
	// après l'arrêt des processus de l'agent et avant que les ports soient rendus.
	prepare func(portBase int, spec *runner.Spec) (stop func(), err error)
	// check lit le résultat structuré ; son erreur fait échouer l'exécution.
	check func(json.RawMessage) error
}

type projectResult struct {
	status projectStatus
	msg    string // cause de l'échec
	runID  int64  // 0 : l'échec a précédé l'enregistrement de l'exécution
}

// projectRun joue une exécution de projet et la clôt.
func (e *Engine) projectRun(ctx context.Context, p store.Project, sub store.Subscription, ps projectSpec) (result projectResult) {
	st := e.d.Store
	label := agentLabel(ps.agent)
	failed := func(msg string) projectResult {
		if ctx.Err() != nil {
			return projectResult{status: projectInterrupted, runID: result.runID}
		}
		return projectResult{status: projectFailed, msg: msg, runID: result.runID}
	}
	def, err := agents.Get(ps.agent)
	if err != nil {
		return failed(err.Error())
	}
	model := e.d.ModelFor(ps.agent, "")
	if err := agents.CheckModel(ps.agent, model); err != nil {
		return failed(err.Error())
	}
	configDir, err := e.ensureSubDir(sub.ID)
	if err != nil {
		return failed(err.Error())
	}
	repo := e.repoDir(p)
	unlock := e.lockRepo(p)
	err = gitops.Fetch(ctx, repo)
	if err == nil {
		err = gitops.AddDetached(ctx, repo, ps.dir, "origin/"+p.DefaultBranch)
	}
	unlock()
	if err != nil {
		return failed(err.Error())
	}
	defer func() {
		unlock := e.lockRepo(p)
		e.logErr("suppression du worktree de "+label, gitops.RemoveDetached(context.Background(), repo, ps.dir))
		unlock()
	}()
	run, err := st.StartProjectRun(p.ID, sub.ID, ps.agent, model)
	if err != nil {
		return failed(err.Error())
	}
	result.runID = run.ID
	// abort clôt une exécution qui n'a pas pu être lancée.
	abort := func(err error) projectResult {
		e.logErr("clôture de l'exécution de "+label, e.closeRun(ctx, run, "failed", store.RunOutcome{Error: err.Error()}))
		return failed(err.Error())
	}
	if ps.started != nil {
		if err := ps.started(run); err != nil {
			return abort(err)
		}
	}
	portBase, releasePorts, err := e.holdPorts()
	if err != nil {
		return abort(err)
	}
	defer releasePorts()
	spec := runner.Spec{
		Binary: e.d.ClaudeBin, WorkDir: ps.dir, ConfigDir: configDir, Token: sub.Token,
		Model: model, SystemPrompt: def.Prompt, Schema: ps.schema, Tools: def.Tools,
		Env: append([]string{"NEWTON_AGENT=" + ps.agent, "NEWTON_PROJECT=" + strconv.FormatInt(p.ID, 10),
			"NEWTON_PORTS=" + portRange(portBase), e.agentPath()}, ps.env...),
		Prompt: ps.prompt, Mark: e.mark(run.ID),
	}
	if ttl := agents.CacheTTL(ps.agent); ttl != "" {
		spec.Env = append(spec.Env, "CLAUDE_CODE_PROMPT_CACHE_TTL="+ttl)
	}
	if spec.Settings, err = e.settingsFile(); err != nil {
		return abort(err)
	}
	slice := e.startQuota(run.ID)
	spec.TmpDir = e.prepareTmp(e.runTmp(run.ID))
	if spec.TmpDir != "" {
		defer e.removeTmp(spec.TmpDir) // after stopDocker: deferred calls run in reverse order
	}
	dockerEnv, stopDocker, err := e.dockerFor(run.ID, slice, spec.TmpDir)
	if err != nil {
		e.finishQuota(slice)
		return abort(err)
	}
	defer stopDocker()
	spec.Env = append(spec.Env, dockerEnv...)
	spec.Wrap = e.d.Quota.WrapAgent(slice)
	spec.Waited = func() time.Duration { return e.measure.waited(spec.Mark) }
	if ps.prepare != nil {
		stop, err := ps.prepare(portBase, &spec)
		if err != nil {
			e.finishQuota(slice)
			return abort(err)
		}
		defer stop()
	}
	e.logErr("socket de mesure des commandes", e.ensureMeasure())
	e.measure.register(spec.Mark, run.ID, slice, runInfo{Agent: ps.agent, ProjectID: p.ID, ProjectName: p.Name, Workdir: ps.dir})
	res, runErr := e.runAgent(ctx, spec)
	e.measure.unregister(spec.Mark)
	oomKills := e.finishQuota(slice)
	if errors.Is(runErr, runner.ErrKilled) && oomKills > 0 {
		runErr = errors.New(e.memoryKillMessage())
	}
	e.recordQuota(sub.ID, res)
	outcome := store.RunOutcome{OOMKills: oomKills, SessionID: res.SessionID, DurationMS: res.DurationMS, CostUSD: res.CostUSD, CostKind: res.CostKind,
		InputTokens: res.Usage.Input, OutputTokens: res.Usage.Output,
		CacheReadTokens: res.Usage.CacheRead, CacheCreationTokens: res.Usage.CacheCreation}
	finish := func(status, msg string) {
		outcome.Error = msg
		e.logErr("clôture de l'exécution de "+label, e.closeRun(ctx, run, status, outcome))
	}
	switch {
	case errors.Is(runErr, runner.ErrCanceled):
		finish("interrupted", "")
		return projectResult{status: projectInterrupted, runID: run.ID}
	case runErr == nil && res.QuotaExhausted():
		until := e.d.Now().Add(quotaRetry).Unix()
		if res.Quota != nil && res.Quota.ResetsAt > e.d.Now().Unix() {
			until = res.Quota.ResetsAt
		}
		e.logErr("pause de quota", e.pauseSub(sub, until, run.ID))
		finish("quota", res.Text)
		return projectResult{status: projectQuota, runID: run.ID}
	case runErr != nil:
		finish("failed", runErr.Error())
		return failed(runErr.Error())
	case res.IsError:
		msg := res.Text
		if msg == "" {
			msg = "le CLI a signalé une erreur sans message"
		}
		finish("failed", msg)
		return failed(msg)
	}
	if err := ps.check(res.Structured); err != nil {
		msg := fmt.Sprintf("%v : %v", workflow.ErrBadOutcome, err)
		finish("failed", msg)
		return failed(msg)
	}
	finish("done", "")
	return projectResult{status: projectDone, runID: run.ID}
}
