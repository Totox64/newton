package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"newton/internal/agents"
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
	var sheet string
	res := e.projectRun(ctx, p, sub, projectSpec{
		agent: "eclaireur", dir: WorktreeDir(e.d.DataDir, p.Name, 0), prompt: scoutPrompt(p), schema: agents.Schema,
		check: func(raw json.RawMessage) error {
			o, err := parseOutcome(raw)
			if err == nil {
				err = workflow.Check("eclaireur", o)
			}
			if err != nil {
				return err
			}
			sheet = strings.TrimSpace(o.Section)
			if o.Status == "question" {
				// L'Éclaireur n'a pas de ticket où attendre une réponse : ses questions vont dans la fiche.
				sheet = "## À demander\n\n" + questionList(o.Questions)
			}
			return nil
		},
	})
	switch res.status {
	case projectInterrupted, projectQuota:
		e.logErr("fiche de lancement", st.SetLaunch(p.ID, "", p.LaunchSheet, ""))
	case projectFailed:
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
		e.logErr("fiche de lancement", st.SetLaunch(p.ID, state, p.LaunchSheet, res.msg))
	case projectDone:
		e.mu.Lock()
		delete(e.scoutTries, p.ID)
		e.mu.Unlock()
		e.logErr("fiche de lancement", st.SetLaunch(p.ID, "done", sheet, ""))
	}
}

// questionList writes one question as it is, and several as a Markdown list, their following lines kept in their item.
func questionList(questions []string) string {
	if len(questions) == 1 {
		return questions[0]
	}
	items := make([]string, len(questions))
	for i, q := range questions {
		items[i] = "- " + strings.ReplaceAll(q, "\n", "\n  ")
	}
	return strings.Join(items, "\n")
}
