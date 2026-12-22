package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"newton/internal/agents"
	"newton/internal/store"
	"newton/internal/subpick"
	"newton/internal/workflow"
)

// MaxAuditProposals est le nombre de propositions qu'un audit peut créer, toutes passes confondues.
const MaxAuditProposals = 5

// AuditInterval sépare un audit automatique de la fin du dernier audit, automatique ou à la demande.
const AuditInterval = 7 * 24 * time.Hour

var (
	// ErrAuditOpen : un audit est en cours ou arrêté.
	ErrAuditOpen = errors.New("Un audit est déjà en cours ou arrêté.")
	// ErrAuditNotNewton : l'audit ne porte que sur le projet Newton.
	ErrAuditNotNewton = errors.New("Un audit ne porte que sur le projet Newton.")
	// ErrAuditNotFailed : relancer et abandonner ne concernent qu'un audit arrêté.
	ErrAuditNotFailed = errors.New("Aucun audit arrêté sur ce projet.")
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

// RetryAudit reprend l'audit arrêté du projet à la passe en échec.
func (e *Engine) RetryAudit(projectID int64) error {
	return e.onFailedAudit(projectID, e.d.Store.RetryAudit)
}

// AbandonAudit clôt l'audit arrêté du projet ; les propositions déjà créées restent.
func (e *Engine) AbandonAudit(projectID int64) error {
	return e.onFailedAudit(projectID, func(id int64) (bool, error) { return e.d.Store.AbandonAudit(id, e.d.Now()) })
}

func (e *Engine) onFailedAudit(projectID int64, act func(auditID int64) (bool, error)) error {
	if _, err := e.d.Store.Project(projectID); err != nil {
		return err
	}
	a, ok, err := e.d.Store.LastAudit(projectID)
	if err != nil {
		return err
	}
	if ok {
		ok, err = act(a.ID)
	}
	if err != nil {
		return err
	}
	if !ok {
		return ErrAuditNotFailed
	}
	e.Wake()
	return nil
}

// autoAudit crée l'audit automatique quand il est dû : aucun audit ouvert, le dernier fini depuis AuditInterval
// (ou aucun), le tableau du projet Newton vide et un abonnement utilisable à cet instant — sinon il attendrait en
// base et partirait plus tard sur un tableau qui n'est plus vide.
func (e *Engine) autoAudit(projects []store.Project, subs []store.Subscription, weights map[int64]map[int64]int, now time.Time) {
	if e.d.NoAutoAudit {
		return
	}
	st := e.d.Store
	if _, open, err := st.OpenAudit(); err != nil || open {
		e.logErr("lecture de l'audit", err)
		return
	}
next:
	for _, p := range projects {
		if !p.IsNewton {
			continue
		}
		if _, ok := subpick.Choose(subs, weights[p.ID], now); !ok {
			continue
		}
		last, ok, err := st.LastAudit(p.ID)
		if err != nil {
			e.logErr("lecture de l'audit", err)
			continue
		}
		if ok && now.Sub(last.EndedAt) < AuditInterval {
			continue
		}
		tickets, err := st.TicketsByProject(p.ID)
		if err != nil {
			e.logErr("lecture des tickets", err)
			continue
		}
		for _, t := range tickets {
			if t.Step != store.StepPropositions && t.Step != "termine" {
				continue next
			}
		}
		_, _, err = st.CreateAudit(p.ID, true, now)
		e.logErr("création de l'audit automatique", err)
		return
	}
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
// fait échouer toute la passe. attach, s'il est là (passe ergonomie), lit la capture que chaque proposition doit
// porter et rend de quoi la ranger.
func parseAudit(raw json.RawMessage, attach func(name string) (func(ticketID int64) error, error)) ([]store.NewProposal, error) {
	var o struct {
		Status    string `json:"status"`
		Proposals []struct {
			Type        string `json:"type"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Capture     string `json:"capture"`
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
		if attach != nil {
			var err error
			if n.Attach, err = attach(p.Capture); err != nil {
				return nil, fmt.Errorf("capture de la proposition « %s » : %w", n.Title, err)
			}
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
		var attach func(string) (func(int64) error, error) // passe ergonomie seulement
		ps := projectSpec{
			agent: "auditeur", dir: auditDir(e.d.DataDir, p.Name), prompt: prompt, schema: agents.AuditSchema,
			env:     []string{"NEWTON_PASSE=" + a.Pass},
			started: func(run store.Run) error { return st.AddAuditRun(a.ID, run.ID, a.Pass) },
			check: func(raw json.RawMessage) (err error) {
				found, err = parseAudit(raw, attach)
				return err
			},
		}
		if a.Pass == store.PassErgonomie {
			ps.schema, ps.prepare = agents.AuditErgonomieSchema, e.prepareErgonomie
			attach = e.readCapture
		}
		res = e.projectRun(ctx, p, sub, ps)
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
