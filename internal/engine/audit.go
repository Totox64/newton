package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"newton/internal/agents"
	"newton/internal/store"
	"newton/internal/subpick"
	"newton/internal/workflow"
)

// MaxAuditProposals is the number of proposals an audit can create, at its selection.
const MaxAuditProposals = 5

// AuditInterval separates an automatic audit from the end of the last full audit, automatic or on demand.
const AuditInterval = 7 * 24 * time.Hour

var (
	// ErrAuditOpen : un audit est en cours ou arrêté.
	ErrAuditOpen = errors.New("Un audit est déjà en cours ou arrêté.")
	// ErrAuditNotNewton : l'audit ne porte que sur le projet Newton.
	ErrAuditNotNewton = errors.New("Un audit ne porte que sur le projet Newton.")
	// ErrAuditNotFailed : relancer et abandonner ne concernent qu'un audit arrêté.
	ErrAuditNotFailed = errors.New("Aucun audit arrêté sur ce projet.")
	// ErrSelectionOpen : une sélection seule est en cours ou arrêtée.
	ErrSelectionOpen = errors.New("Une sélection est déjà en cours ou arrêtée.")
	// ErrReserveEmpty : une sélection seule n'a rien à choisir.
	ErrReserveEmpty = errors.New("La réserve est vide.")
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
		return e.openError(ErrAuditOpen)
	}
	e.Wake()
	return nil
}

// StartSelection starts a selection on the reserve of the Newton project alone, without playing any pass.
func (e *Engine) StartSelection(projectID int64) error {
	p, err := e.d.Store.Project(projectID)
	if err != nil {
		return err
	}
	if !p.IsNewton {
		return ErrAuditNotNewton
	}
	_, ok, err := e.d.Store.CreateSelection(p.ID, e.d.Now())
	if err != nil {
		return err
	}
	if !ok {
		return e.openError(ErrReserveEmpty)
	}
	e.Wake()
	return nil
}

// openError says why a creation was refused: what is open on the instance, or else none.
func (e *Engine) openError(none error) error {
	a, ok, err := e.d.Store.OpenAudit()
	switch {
	case err != nil:
		return err
	case !ok:
		return none
	case a.SelectionOnly:
		return ErrSelectionOpen
	}
	return ErrAuditOpen
}

// RetryAudit reprend l'audit arrêté du projet à la passe en échec.
func (e *Engine) RetryAudit(projectID int64) error {
	return e.onFailedAudit(projectID, e.d.Store.RetryAudit)
}

// AbandonAudit closes the stopped audit of the project; its candidates stay in reserve.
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

// autoAudit creates the automatic audit when it is due: nothing open, the last full audit (selections alone ignored)
// finished for AuditInterval or absent, the board of the Newton project empty and a subscription usable right now.
// Otherwise it would wait in the database and start later on a board that is no longer empty.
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
		last, ok, err := st.LastFullAudit(p.ID)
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

// knownSubjects writes the lists of what must not be proposed again.
func (e *Engine) knownSubjects(p store.Project, b *strings.Builder) error {
	rejections, err := e.d.Store.Rejections(p.ID)
	if err != nil {
		return err
	}
	tickets, err := e.d.Store.TicketsByProject(p.ID)
	if err != nil {
		return err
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
	promptList(b, "Propositions déjà rejetées", rejected)
	promptList(b, "Propositions en attente", proposed)
	promptList(b, "Tickets ouverts", open)
	return nil
}

func promptList(b *strings.Builder, title string, lines []string) {
	fmt.Fprintf(b, "\n## %s\n\n", title)
	if len(lines) == 0 {
		b.WriteString("Aucun.\n")
	}
	for _, l := range lines {
		fmt.Fprintf(b, "- %s\n", oneLine(l))
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// auditPrompt rédige la consigne d'une passe, avec ce qui ne doit pas être proposé de nouveau.
func (e *Engine) auditPrompt(p store.Project, a store.Audit) (string, error) {
	candidates, err := e.d.Store.Candidates(p.ID)
	if err != nil {
		return "", err
	}
	var current, reserve []string
	for _, c := range candidates {
		if c.Audit == a.ID {
			current = append(current, c.Title)
		} else {
			reserve = append(reserve, c.Title)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Projet : %s (branche principale : %s)\n\nPasse : %s\n", p.Name, p.DefaultBranch, store.PassName(a.Pass))
	if err := e.knownSubjects(p, &b); err != nil {
		return "", err
	}
	promptList(&b, "Candidats déjà trouvés dans cet audit", current)
	promptList(&b, "Candidats en réserve", reserve)
	return b.String(), nil
}

// selectionPrompt writes the prompt of the selection: the known subjects, how many proposals may be created, then the
// reserve and the candidates of this audit.
func (e *Engine) selectionPrompt(p store.Project, a store.Audit, candidates []store.Candidate) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "Projet : %s (branche principale : %s)\n\nSélection\nPropositions à retenir au plus : %d\n",
		p.Name, p.DefaultBranch, max(MaxAuditProposals-a.Created, 0))
	if err := e.knownSubjects(p, &b); err != nil {
		return "", err
	}
	section := func(title string, reserved bool) {
		fmt.Fprintf(&b, "\n## %s\n", title)
		none := true
		for _, c := range candidates {
			if (c.Audit != a.ID) != reserved {
				continue
			}
			none = false
			fmt.Fprintf(&b, "\n### Candidat %d — %s\nType : %s · origine : audit %d, passe %s\n\n%s\n",
				c.ID, oneLine(c.Title), c.Kind, c.Audit, store.PassName(c.Pass), c.Description)
		}
		if none {
			b.WriteString("\nAucun.\n")
		}
	}
	section("Candidats en réserve (à revérifier)", true)
	section("Candidats de cet audit", false)
	return b.String(), nil
}

// parseAudit reads the result of a pass. The Auditor asks no question, and a malformed candidate fails the whole
// pass. read, when set (ergonomics pass), reads the capture that every candidate must carry.
func parseAudit(raw json.RawMessage, read func(name string) ([]byte, error)) ([]store.Candidate, error) {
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
	var out []store.Candidate
	for _, p := range o.Proposals {
		n := store.Candidate{Kind: p.Type, Title: strings.TrimSpace(p.Title), Description: strings.TrimSpace(p.Description)}
		switch {
		case n.Kind != "feature" && n.Kind != "bug":
			return nil, fmt.Errorf("type de proposition invalide : %q", n.Kind)
		case n.Title == "" || utf8.RuneCountInString(n.Title) > store.MaxTitle:
			return nil, errors.New("titre de proposition vide ou trop long")
		case n.Description == "" || utf8.RuneCountInString(n.Description) > store.MaxDescription:
			return nil, errors.New("description de proposition vide ou trop longue")
		}
		if read != nil {
			var err error
			if n.Capture, err = read(p.Capture); err != nil {
				return nil, fmt.Errorf("capture de la proposition « %s » : %w", n.Title, err)
			}
		}
		out = append(out, n)
	}
	return out, nil
}

// parseSelection reads the result of the selection: numbers of candidates, each cited once at most. A candidate that
// is not cited stays in reserve, so an omission loses nothing.
func parseSelection(raw json.RawMessage, candidates []store.Candidate) (selected, discarded []int64, err error) {
	var o struct {
		Status    string  `json:"status"`
		Selected  []int64 `json:"selected"`
		Discarded []int64 `json:"discarded"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil, nil, err
	}
	if o.Status != "done" {
		return nil, nil, fmt.Errorf("statut %q au lieu de done", o.Status)
	}
	if o.Selected == nil || o.Discarded == nil {
		return nil, nil, errors.New("liste des candidats retenus ou écartés absente")
	}
	uncited := map[int64]bool{}
	for _, c := range candidates {
		uncited[c.ID] = true
	}
	for _, id := range slices.Concat(o.Selected, o.Discarded) {
		if !uncited[id] {
			return nil, nil, fmt.Errorf("candidat %d inconnu ou cité deux fois", id)
		}
		delete(uncited, id)
	}
	return o.Selected, o.Discarded, nil
}

// applySelection creates the proposals of a successful selection and closes the audit. A selected candidate whose title
// is that of a rejection or of an earlier selected one (case and surrounding spaces ignored) is discarded; those beyond
// the cap stay in reserve.
func (e *Engine) applySelection(a store.Audit, candidates []store.Candidate, selected, discarded []int64) error {
	// Read again now: a proposal may have been rejected during the selection.
	rejections, err := e.d.Store.Rejections(a.ProjectID)
	if err != nil {
		return err
	}
	var taken []string
	for _, r := range rejections {
		taken = append(taken, strings.TrimSpace(r.Title))
	}
	titles := map[int64]string{}
	for _, c := range candidates {
		titles[c.ID] = strings.TrimSpace(c.Title)
	}
	var kept []int64
	for _, id := range selected {
		title := titles[id]
		switch {
		case slices.ContainsFunc(taken, func(t string) bool { return strings.EqualFold(t, title) }):
			discarded = append(discarded, id)
		case len(kept) < MaxAuditProposals-a.Created:
			kept, taken = append(kept, id), append(taken, title)
		}
	}
	return e.d.Store.FinishSelection(a.ID, kept, discarded, e.placeCapture, e.d.Now())
}

// auditDir est le dossier de travail de l'Auditeur, distinct de celui de l'Éclaireur.
func auditDir(dataDir, project string) string {
	return filepath.Join(dataDir, "worktrees", project, "auditeur")
}

// auditStep is the current step of an audit, pass or selection: what to ask the Auditor, and how to record its answer.
type auditStep struct {
	spec  projectSpec
	apply func() error
}

func (e *Engine) passStep(p store.Project, a store.Audit) (auditStep, error) {
	prompt, err := e.auditPrompt(p, a)
	if err != nil {
		return auditStep{}, err
	}
	var found []store.Candidate
	var read func(string) ([]byte, error) // ergonomics pass only
	ps := projectSpec{prompt: prompt, schema: agents.AuditSchema}
	if a.Pass == store.PassErgonomie {
		ps.schema, ps.prepare, read = agents.AuditErgonomieSchema, e.prepareErgonomie, e.readCapture
	}
	ps.check = func(raw json.RawMessage) (err error) {
		found, err = parseAudit(raw, read)
		return err
	}
	return auditStep{ps, func() error { return e.d.Store.FinishPass(a.ID, found, e.d.Now()) }}, nil
}

func (e *Engine) selectionStep(p store.Project, a store.Audit) (auditStep, error) {
	candidates, err := e.d.Store.Candidates(p.ID)
	if err != nil {
		return auditStep{}, err
	}
	prompt, err := e.selectionPrompt(p, a, candidates)
	if err != nil {
		return auditStep{}, err
	}
	var selected, discarded []int64
	ps := projectSpec{prompt: prompt, schema: agents.AuditSelectionSchema}
	// An interface defect found by an earlier audit is checked in an isolated copy.
	if slices.ContainsFunc(candidates, func(c store.Candidate) bool { return c.Audit != a.ID && c.Pass == store.PassErgonomie }) {
		ps.prepare = e.prepareErgonomie
	}
	ps.check = func(raw json.RawMessage) (err error) {
		selected, discarded, err = parseSelection(raw, candidates)
		return err
	}
	return auditStep{ps, func() error { return e.applySelection(a, candidates, selected, discarded) }}, nil
}

// auditPass plays the current step of an audit, already claimed.
func (e *Engine) auditPass(ctx context.Context, a store.Audit, p store.Project, sub store.Subscription) {
	st := e.d.Store
	var res projectResult
	build := e.passStep
	if a.Pass == store.PassSelection {
		build = e.selectionStep
	}
	step, err := build(p, a)
	if err != nil {
		res = projectResult{status: projectFailed, msg: err.Error()}
	} else {
		ps := step.spec
		ps.agent, ps.dir, ps.env = "auditeur", auditDir(e.d.DataDir, p.Name), []string{"NEWTON_PASSE=" + a.Pass}
		ps.started = func(run store.Run) error { return st.AddAuditRun(a.ID, run.ID, a.Pass) }
		res = e.projectRun(ctx, p, sub, ps)
	}
	if res.status == projectDone {
		err := step.apply()
		if err == nil {
			return
		}
		e.logErr("enregistrement du résultat de l'audit", err)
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
