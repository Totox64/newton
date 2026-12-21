package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"newton/internal/agents"
	"newton/internal/gitops"
	"newton/internal/runner"
	"newton/internal/store"
	"newton/internal/workflow"
)

// scoutJobs lance l'Éclaireur des projets qui n'ont pas de fiche de lancement, dans la limite de free agents.
// Rend le nombre d'Éclaireurs lancés.
func (e *Engine) scoutJobs(ctx context.Context, projects []store.Project, choose func(projectID int64) (store.Subscription, bool), free int) int {
	launched := 0
	for _, p := range projects {
		if launched >= free {
			break
		}
		if p.LaunchState != "" {
			continue
		}
		sub, ok := choose(p.ID)
		if !ok {
			continue // aucun abonnement utilisable pour ce projet
		}
		if ok, err := e.d.Store.ClaimLaunch(p.ID); err != nil || !ok {
			e.logErr("prise de la fiche de lancement", err)
			continue
		}
		e.mu.Lock()
		e.scouting[p.ID] = true
		e.mu.Unlock()
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			defer e.Wake()
			defer func() {
				e.mu.Lock()
				delete(e.scouting, p.ID)
				e.mu.Unlock()
				e.measure.admit()
			}()
			e.scout(ctx, p, sub)
		}()
		launched++
	}
	return launched
}

// scouts rend le nombre d'Éclaireurs en cours : ils comptent dans la limite des agents.
func (e *Engine) scouts() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.scouting)
}

func scoutPrompt(p store.Project) string {
	return fmt.Sprintf("Projet : %s (branche principale : %s)\n\nRédige la fiche de lancement de ce projet : "+
		"comment le démarrer et le tester, avec les rubriques demandées.\n", p.Name, p.DefaultBranch)
}

// scout fait écrire la fiche de lancement d'un projet par l'Éclaireur, dans un worktree temporaire
// sur la branche principale, supprimé ensuite.
func (e *Engine) scout(ctx context.Context, p store.Project, sub store.Subscription) {
	st := e.d.Store
	failed := func(msg string) {
		if ctx.Err() != nil {
			e.logErr("fiche de lancement", st.SetLaunch(p.ID, "", p.LaunchSheet, ""))
			return
		}
		e.mu.Lock()
		retry := e.scoutTries[p.ID] < workflow.MaxRetries
		if retry {
			e.scoutTries[p.ID]++
		} else {
			delete(e.scoutTries, p.ID)
		}
		e.mu.Unlock()
		state := "failed"
		if retry {
			state = "" // une relance, au prochain passage
			e.event(store.Event{Kind: store.EventRelance, ProjectID: p.ID, SubscriptionID: sub.ID,
				Message: "Relance automatique de l'Éclaireur après un échec"})
		}
		e.logErr("fiche de lancement", st.SetLaunch(p.ID, state, p.LaunchSheet, msg))
	}
	def, err := agents.Get("eclaireur")
	if err != nil {
		failed(err.Error())
		return
	}
	model := e.d.ModelFor("eclaireur", "")
	if err := agents.CheckModel("eclaireur", model); err != nil {
		failed(err.Error())
		return
	}
	configDir, err := e.ensureSubDir(sub.ID)
	if err != nil {
		failed(err.Error())
		return
	}
	repo := e.repoDir(p)
	dir := WorktreeDir(e.d.DataDir, p.Name, 0)
	unlock := e.lockRepo(p)
	err = gitops.Fetch(ctx, repo)
	if err == nil {
		err = gitops.AddDetached(ctx, repo, dir, "origin/"+p.DefaultBranch)
	}
	unlock()
	if err != nil {
		failed(err.Error())
		return
	}
	defer func() {
		unlock := e.lockRepo(p)
		e.logErr("suppression du worktree de l'Éclaireur", gitops.RemoveDetached(context.Background(), repo, dir))
		unlock()
	}()
	run, err := st.StartProjectRun(p.ID, sub.ID, "eclaireur", model)
	if err != nil {
		failed(err.Error())
		return
	}
	portBase, releasePorts, err := e.holdPorts()
	if err != nil {
		e.logErr("clôture de l'exécution de l'Éclaireur", e.closeRun(ctx, run, "failed", store.RunOutcome{Error: err.Error()}))
		failed(err.Error())
		return
	}
	defer releasePorts()
	spec := runner.Spec{
		Binary: e.d.ClaudeBin, WorkDir: dir, ConfigDir: configDir, Token: sub.Token,
		Model: model, SystemPrompt: def.Prompt, Schema: agents.Schema, Tools: def.Tools,
		Env: []string{"NEWTON_AGENT=eclaireur", "NEWTON_PROJECT=" + strconv.FormatInt(p.ID, 10),
			"NEWTON_PORTS=" + portRange(portBase), e.agentPath()},
		Prompt: scoutPrompt(p), Mark: e.mark(run.ID),
	}
	if spec.Settings, err = e.settingsFile(); err != nil {
		e.logErr("clôture de l'exécution de l'Éclaireur", e.closeRun(ctx, run, "failed", store.RunOutcome{Error: err.Error()}))
		failed(err.Error())
		return
	}
	slice := e.startQuota(run.ID)
	dockerEnv, stopDocker, err := e.dockerFor(run.ID, slice)
	if err != nil {
		e.finishQuota(slice)
		e.logErr("clôture de l'exécution de l'Éclaireur", e.closeRun(ctx, run, "failed", store.RunOutcome{Error: err.Error()}))
		failed(err.Error())
		return
	}
	defer stopDocker()
	spec.Env = append(spec.Env, dockerEnv...)
	spec.Wrap = e.d.Quota.WrapAgent(slice)
	spec.Waited = func() time.Duration { return e.measure.waited(spec.Mark) }
	e.logErr("socket de mesure des commandes", e.ensureMeasure())
	e.measure.register(spec.Mark, run.ID, slice, runInfo{ProjectID: p.ID, ProjectName: p.Name, Workdir: dir})
	res, runErr := e.d.Run(ctx, spec)
	e.measure.unregister(spec.Mark)
	oomKills := e.finishQuota(slice)
	if errors.Is(runErr, runner.ErrKilled) && oomKills > 0 {
		runErr = errors.New(e.memoryKillMessage())
	}
	e.recordQuota(sub.ID, res)
	outcome := store.RunOutcome{OOMKills: oomKills, SessionID: res.SessionID, DurationMS: res.DurationMS, CostUSD: res.CostUSD,
		InputTokens: res.Usage.Input, OutputTokens: res.Usage.Output,
		CacheReadTokens: res.Usage.CacheRead, CacheCreationTokens: res.Usage.CacheCreation}
	finish := func(status, msg string) {
		outcome.Error = msg
		e.logErr("clôture de l'exécution de l'Éclaireur", e.closeRun(ctx, run, status, outcome))
	}
	switch {
	case errors.Is(runErr, runner.ErrCanceled):
		finish("interrupted", "")
		e.logErr("fiche de lancement", st.SetLaunch(p.ID, "", p.LaunchSheet, ""))
		return
	case runErr == nil && res.QuotaExhausted():
		until := e.d.Now().Add(quotaRetry).Unix()
		if res.Quota != nil && res.Quota.ResetsAt > e.d.Now().Unix() {
			until = res.Quota.ResetsAt
		}
		e.logErr("pause de quota", e.pauseSub(sub, until, run.ID))
		finish("quota", res.Text)
		e.logErr("fiche de lancement", st.SetLaunch(p.ID, "", p.LaunchSheet, ""))
		return
	case runErr != nil:
		finish("failed", runErr.Error())
		failed(runErr.Error())
		return
	case res.IsError:
		msg := res.Text
		if msg == "" {
			msg = "le CLI a signalé une erreur sans message"
		}
		finish("failed", msg)
		failed(msg)
		return
	}
	o, err := parseOutcome(res.Structured)
	if err == nil {
		err = workflow.Check("eclaireur", o)
	}
	if err != nil {
		msg := fmt.Sprintf("%v : %v", workflow.ErrBadOutcome, err)
		finish("failed", msg)
		failed(msg)
		return
	}
	sheet := strings.TrimSpace(o.Section)
	if o.Status == "question" {
		// L'Éclaireur n'a pas de ticket où attendre une réponse : la question va dans la fiche.
		sheet = "## À demander\n\n" + strings.TrimSpace(o.Question)
	}
	finish("done", "")
	e.mu.Lock()
	delete(e.scoutTries, p.ID)
	e.mu.Unlock()
	e.logErr("fiche de lancement", st.SetLaunch(p.ID, "done", sheet, ""))
}
