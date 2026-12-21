package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"newton/internal/agents"
	"newton/internal/store"
	"newton/internal/workflow"
)

// MaxAuditProposals est le nombre de propositions qu'un audit peut créer, toutes passes confondues.
const MaxAuditProposals = 5

var (
	// ErrAuditOpen : un audit est en cours ou arrêté.
	ErrAuditOpen = errors.New("Un audit est déjà en cours ou arrêté.")
	// ErrAuditNotNewton : l'audit ne porte que sur le projet Newton.
	ErrAuditNotNewton = errors.New("Un audit ne porte que sur le projet Newton.")
)

// StartAudit lance un audit à la demande sur le projet Newton, même si son tableau n'est pas vide.
func (e *Engine) StartAudit(projectID int64) error {
	p, err := e.d.Store.Project(projectID)
	if err != nil {
		return err
	}
	if !p.IsNewton {
		return ErrAuditNotNewton
	}
	_, ok, err := e.d.Store.CreateAudit(p.ID, false, e.d.Now())
	if err != nil {
		return err
	}
	if !ok {
		return ErrAuditOpen
	}
	e.Wake()
	return nil
}

// auditJobs lance la passe en attente de l'audit ouvert, s'il reste une place. Rend le nombre lancé (0 ou 1).
func (e *Engine) auditJobs(ctx context.Context, projects []store.Project, choose func(projectID int64) (store.Subscription, bool), free int) int {
	st := e.d.Store
	a, ok, err := st.OpenAudit()
	if err != nil {
		e.logErr("lecture de l'audit", err)
		return 0
	}
	if !ok || a.State != store.AuditIdle || free <= 0 {
		return 0
	}
	for _, p := range projects {
		if p.ID != a.ProjectID || !p.IsNewton {
			continue
		}
		sub, ok := choose(p.ID)
		if !ok {
			return 0 // aucun abonnement utilisable : la passe attend
		}
		if ok, err := st.ClaimAudit(a.ID); err != nil || !ok {
			e.logErr("prise d'une passe d'audit", err)
			return 0
		}
		e.mu.Lock()
		e.auditing++
		e.mu.Unlock()
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			defer e.Wake()
			defer func() {
				e.mu.Lock()
				e.auditing--
				e.mu.Unlock()
				e.measure.admit()
			}()
			e.auditPass(ctx, a, p, sub)
		}()
		return 1
	}
	return 0
}

// audits rend le nombre de passes d'audit en cours : elles comptent dans la limite des agents.
func (e *Engine) audits() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.auditing
}

// auditPrompt rédige la consigne d'une passe, avec ce qui ne doit pas être proposé de nouveau.
func (e *Engine) auditPrompt(p store.Project, a store.Audit) (string, error) {
	rejections, err := e.d.Store.Rejections(p.ID)
	if err != nil {
		return "", err
	}
	tickets, err := e.d.Store.TicketsByProject(p.ID)
	if err != nil {
		return "", err
	}
	var proposed, open []string
	for _, t := range tickets {
		switch t.Step {
		case store.StepPropositions:
			proposed = append(proposed, t.Title)
		case "termine":
		default:
			open = append(open, t.Title)
		}
	}
	var rejected []string
	for _, r := range rejections {
		rejected = append(rejected, r.Title+" (motif : "+r.Reason+")")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Projet : %s (branche principale : %s)\n\nPasse : %s\nPropositions encore permises : %d\n",
		p.Name, p.DefaultBranch, store.PassName(a.Pass), MaxAuditProposals-a.Created)
	list := func(title string, lines []string) {
		fmt.Fprintf(&b, "\n## %s\n\n", title)
		if len(lines) == 0 {
			b.WriteString("Aucun.\n")
		}
		for _, l := range lines {
			fmt.Fprintf(&b, "- %s\n", strings.Join(strings.Fields(l), " "))
		}
	}
	list("Propositions déjà rejetées", rejected)
	list("Propositions en attente", proposed)
	list("Tickets ouverts", open)
	return b.String(), nil
}

// parseAudit lit le résultat d'une passe. L'Auditeur ne pose pas de question, et une proposition mal formée
// fait échouer toute la passe.
func parseAudit(raw json.RawMessage) ([]store.NewProposal, error) {
	var o struct {
		Status    string `json:"status"`
		Proposals []struct {
			Type        string `json:"type"`
			Title       string `json:"title"`
			Description string `json:"description"`
		} `json:"proposals"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil, err
	}
	if o.Status != "done" {
		return nil, fmt.Errorf("statut %q au lieu de done", o.Status)
	}
	if o.Proposals == nil {
		return nil, errors.New("liste des propositions absente")
	}
	var out []store.NewProposal
	for _, p := range o.Proposals {
		n := store.NewProposal{Kind: p.Type, Title: strings.TrimSpace(p.Title), Description: strings.TrimSpace(p.Description)}
		switch {
		case n.Kind != "feature" && n.Kind != "bug":
			return nil, fmt.Errorf("type de proposition invalide : %q", n.Kind)
		case n.Title == "" || utf8.RuneCountInString(n.Title) > store.MaxTitle:
			return nil, errors.New("titre de proposition vide ou trop long")
		case n.Description == "" || utf8.RuneCountInString(n.Description) > store.MaxDescription:
			return nil, errors.New("description de proposition vide ou trop longue")
		}
		out = append(out, n)
	}
	return out, nil
}

// keepProposals écarte les titres déjà rejetés (casse et espaces de début et de fin ignorés), puis garde les
// premières propositions dans la limite de free.
func keepProposals(all []store.NewProposal, rejections []store.Rejection, free int) (kept []store.NewProposal, discarded int) {
next:
	for _, p := range all {
		for _, r := range rejections {
			if strings.EqualFold(strings.TrimSpace(r.Title), p.Title) {
				discarded++
				continue next
			}
		}
		if len(kept) >= free {
			discarded++
			continue
		}
		kept = append(kept, p)
	}
	return kept, discarded
}

// applyAudit crée les propositions gardées d'une passe réussie et fait avancer l'audit.
func (e *Engine) applyAudit(a store.Audit, all []store.NewProposal) error {
	// Relus maintenant : une proposition a pu être rejetée pendant la passe.
	rejections, err := e.d.Store.Rejections(a.ProjectID)
	if err != nil {
		return err
	}
	kept, discarded := keepProposals(all, rejections, MaxAuditProposals-a.Created)
	return e.d.Store.FinishPass(a.ID, kept, discarded, a.Created+len(kept) >= MaxAuditProposals, e.d.Now())
}

// auditDir est le dossier de travail de l'Auditeur, distinct de celui de l'Éclaireur.
func auditDir(dataDir, project string) string {
	return filepath.Join(dataDir, "worktrees", project, "auditeur")
}

// auditPass joue la passe courante d'un audit déjà prise.
func (e *Engine) auditPass(ctx context.Context, a store.Audit, p store.Project, sub store.Subscription) {
	st := e.d.Store
	var res projectResult
	var found []store.NewProposal
	prompt, err := e.auditPrompt(p, a)
	if err != nil {
		res = projectResult{status: projectFailed, msg: err.Error()}
	} else {
		res = e.projectRun(ctx, p, sub, projectSpec{
			agent: "auditeur", dir: auditDir(e.d.DataDir, p.Name), prompt: prompt, schema: agents.AuditSchema,
			env:     []string{"NEWTON_PASSE=" + a.Pass},
			started: func(run store.Run) error { return st.AddAuditRun(a.ID, run.ID, a.Pass) },
			check: func(raw json.RawMessage) (err error) {
				found, err = parseAudit(raw)
				return err
			},
		})
	}
	if res.status == projectDone {
		err := e.applyAudit(a, found)
		if err == nil {
			return
		}
		e.logErr("enregistrement des propositions", err)
		res = projectResult{status: projectFailed, msg: err.Error(), runID: res.runID}
	}
	if res.status == projectFailed {
		e.auditFailed(a, sub, res)
		return
	}
	e.logErr("reprise de la passe d'audit", st.ReleaseAudit(a.ID))
}

// auditFailed note l'échec d'une passe : une relance, puis l'audit est arrêté.
func (e *Engine) auditFailed(a store.Audit, sub store.Subscription, res projectResult) {
	// Sans exécution enregistrée, aucune clôture n'a écrit l'échec au journal.
	if res.runID == 0 {
		e.event(store.Event{Kind: store.EventEchec, ProjectID: a.ProjectID, SubscriptionID: sub.ID,
			Message: "Échec d'une passe de l'Auditeur avant son exécution"})
	}
	retry := a.Tries < workflow.MaxRetries
	if retry {
		e.event(store.Event{Kind: store.EventRelance, ProjectID: a.ProjectID, SubscriptionID: sub.ID,
			Message: "Relance automatique de l'Auditeur après un échec"})
	}
	e.logErr("échec de la passe d'audit", e.d.Store.FailPass(a.ID, res.msg, retry, e.d.Now()))
}
