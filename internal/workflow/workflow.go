// Package workflow porte les règles qui font avancer un ticket.
// Ce sont des fonctions pures : elles prennent un ticket et un événement et rendent le ticket suivant.
package workflow

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"newton/internal/store"
)

const (
	// MaxRetries : relances automatiques d'une exécution qui échoue.
	MaxRetries = 1
	// MinAgentLimit et MaxAgentLimit bornent le réglage du nombre d'agents en même temps.
	MinAgentLimit = 1
	MaxAgentLimit = 20
)

var (
	// ErrNotWaiting : le ticket n'est pas dans l'état qui permet l'action demandée.
	ErrNotWaiting = errors.New("le ticket n'est pas en attente de cette action")
	// ErrProposal refuse la pause et l'annulation d'une proposition.
	ErrProposal = errors.New("une proposition se valide ou se rejette avec un motif")
	// ErrBadPart : la partie de fiche désignée ne peut pas être modifiée ici.
	ErrBadPart = errors.New("partie de fiche invalide pour cette action")
	// ErrNoArchitecture refuses to redo the architecture at the mockup stop: it is not written yet.
	ErrNoArchitecture = errors.New("L'architecture n'est pas encore écrite : demande une modification de la spec ou du design.")
	// ErrBadOutcome : le résultat rendu par l'agent n'est pas utilisable.
	ErrBadOutcome = errors.New("résultat de l'agent invalide")
)

// Outcome est le résultat structuré rendu par un agent.
type Outcome struct {
	Status  string // "done" ou "question"
	Section string
	// Questions are the independent questions of a "question" status, in the order the agent gave them.
	Questions []string
	TouchesUI bool   // Analyste : le ticket change quelque chose de visible
	Verdict   string // Relecteur et Testeur : "ok" ou "retour"
	// LaunchSheet : Testeur, fiche de lancement corrigée du projet (vide si elle n'a pas changé).
	LaunchSheet string
	// PRTitle : Développeur, titre de PR proposé (type(scope): description).
	PRTitle string
	// Steps is the total number of steps of the architecture in force, from the Architect; 0 or less when unknown.
	Steps int
	// LastStep is the last step of the architecture done by the Developer; nil when it gives none.
	LastStep *int
	// Replies are the answers of the Developer to the discussion threads of the pull request.
	Replies []Reply
	// Findings are the defects reported outside the ticket; only their title and description are set.
	Findings []store.Finding
}

// ValidAgentLimit lit la saisie du nombre d'agents en même temps.
func ValidAgentLimit(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < MinAgentLimit || n > MaxAgentLimit {
		return 0, fmt.Errorf("un nombre entier de %d à %d est attendu", MinAgentLimit, MaxAgentLimit)
	}
	return n, nil
}

type role struct{ step, part string }

var roles = map[string]role{
	"analyste":    {"specification", "spec"},
	"designer":    {"specification", "design"},
	"architecte":  {"specification", "architecture"},
	"developpeur": {"developpement", "developpement"},
	"relecteur":   {"revue", "revue"},
	"testeur":     {"recette", "recette"},
}

// StepOf renvoie la colonne dans laquelle un agent travaille.
func StepOf(agent string) string { return roles[agent].step }

// PartOf renvoie la partie de fiche qu'un agent écrit.
func PartOf(agent string) string { return roles[agent].part }

// Autonomous dit si le ticket saute les points d'arrêt : son propre réglage, sinon celui du projet.
func Autonomous(t store.Ticket, p store.Project) bool {
	if t.Autonomous != nil {
		return *t.Autonomous
	}
	return p.Autonomous
}

// HasDesigner reports whether the ticket goes through the Designer.
func HasDesigner(t store.Ticket) bool { return t.Kind == "feature" && t.TouchesUI }

// AtMockupStop reports whether the ticket waits for the user to validate its spec and mockup. It keeps the Designer
// as its agent, which tells this stop from the one after the architecture, where no agent is set.
func AtMockupStop(t store.Ticket) bool {
	return t.Step == "specification" && t.State == "validation" && t.Agent == "designer"
}

// Check dit si le résultat rendu par un agent est utilisable.
func Check(agent string, o Outcome) error {
	switch o.Status {
	case "question":
		if !slices.ContainsFunc(o.Questions, func(q string) bool { return strings.TrimSpace(q) != "" }) {
			return fmt.Errorf("%w : statut question sans question", ErrBadOutcome)
		}
		return nil
	case "done":
		if strings.TrimSpace(o.Section) == "" {
			return fmt.Errorf("%w : statut done sans contenu", ErrBadOutcome)
		}
		if (agent == "relecteur" || agent == "testeur") && o.Verdict != "ok" && o.Verdict != "retour" {
			return fmt.Errorf("%w : verdict %q, « ok » ou « retour » attendu", ErrBadOutcome, o.Verdict)
		}
		return nil
	}
	return fmt.Errorf("%w : statut %q inconnu", ErrBadOutcome, o.Status)
}

// to place le ticket devant un agent, prêt à être lancé.
func to(t store.Ticket, agent string) store.Ticket {
	t.Agent, t.Step, t.State, t.Motive = agent, StepOf(agent), "idle", store.MotiveNormal
	return t
}

// Start fait entrer un ticket du Backlog dans le workflow.
func Start(t store.Ticket) store.Ticket {
	t.Agent, t.Step = "analyste", StepOf("analyste")
	// A failure before the first run (worktree) left its motive: it is kept.
	t.Cause, t.Motive = store.CauseFirst, cmp.Or(t.Motive, store.MotiveNormal)
	return t
}

// Done applique le résultat réussi d'un agent. autonomous dit si le ticket saute les points d'arrêt.
func Done(t store.Ticket, o Outcome, autonomous bool) store.Ticket {
	t = done(t, o, autonomous)
	// Le commentaire de l'utilisateur vaut pour tout le tronçon qu'il a relancé : il tombe au point d'arrêt suivant.
	if t.State == "validation" || t.Step == "integration" {
		t.Feedback, t.FeedbackFrom = "", ""
	}
	return t
}

func done(t store.Ticket, o Outcome, autonomous bool) store.Ticket {
	agent := t.Agent
	t.Retries, t.Error = 0, ""
	// A rewritten spec, design or architecture makes the next review cover the whole diff, and the next recette check
	// every criterion.
	if StepOf(agent) == "specification" {
		t.ReviewedSHA, t.TestedSHA = "", ""
	}
	switch agent {
	case "analyste":
		t.TouchesUI = o.TouchesUI
		if HasDesigner(t) {
			return to(t, "designer")
		}
		return to(t, "architecte")
	case "designer":
		if autonomous {
			return to(t, "architecte")
		}
		t.State = "validation"
		return t
	case "architecte":
		t.StepsTotal, t.StepsDone = max(0, o.Steps), 0
		if autonomous {
			return develop(t)
		}
		t.Agent, t.State = "", "validation"
		return t
	case "developpeur":
		// A run of a first realisation which stops before the last step puts the ticket back in front of the
		// Développeur: neither a return nor a restart.
		if n, err := LastStep(t, o); err == nil && n > 0 && n < t.StepsTotal {
			t.StepsDone = n
			return to(t, "developpeur")
		}
		t.StepsTotal, t.StepsDone = 0, 0
		// Un correctif de CI ne change pas la nature du ticket : sa proposition de titre est ignorée. Neither does the
		// integration of the main branch after an early conflict.
		if p := strings.TrimSpace(o.PRTitle); p != "" && !t.CIFix && t.HeldAgent == "" {
			t.PRTitle = p
		}
		// The review was still to come: it runs as it would have without the conflict.
		if t.HeldAgent == "relecteur" {
			t = release(t)
		}
		return to(t, "relecteur")
	case "relecteur", "testeur":
		// The resolution of a conflict found before the recette is now reviewed: the ticket is back on its way.
		if agent == "relecteur" && t.HeldAgent == "testeur" {
			t = release(t)
		}
		if o.Verdict == "retour" {
			t = to(t, "developpeur")
			// A return of the Reviewer on a fix keeps the cause of that fix, and a ticket whose cycle is not known stays so.
			switch {
			case agent == "testeur":
				t.Cause = store.CauseTester
			case t.Cause == store.CauseFirst:
				t.Cause = store.CauseReviewer
			}
			return t
		}
		if agent == "relecteur" && t.CIFix {
			// Correctif de CI ou de conflit relu : retour à la CI, sans refaire la recette.
			t.Agent, t.Step, t.State, t.CIFix, t.FixBase = "", "integration", "idle", false, ""
			return t
		}
		if agent == "relecteur" {
			return to(t, "testeur")
		}
		if autonomous {
			t.Agent, t.Step, t.State = "", "integration", "idle"
			return t
		}
		t.Agent, t.State = "", "validation"
		return t
	}
	return t
}

// release ends an early conflict: the ticket gets back the cause it had before.
func release(t store.Ticket) store.Ticket {
	t.Cause, t.HeldAgent, t.HeldCause = t.HeldCause, "", ""
	return t
}

// develop places the ticket in front of the Developer once its specification is accepted: the first realisation.
func develop(t store.Ticket) store.Ticket {
	t = to(t, "developpeur")
	t.Cause = store.CauseFirst
	return t
}

// Interrupted puts back a ticket whose run was cut (quota, stop of Newton): it restarts on its own.
func Interrupted(t store.Ticket) store.Ticket {
	t.State, t.Motive = "idle", store.MotiveResume
	return t
}

// Failed applique l'échec d'une exécution : une relance automatique, puis l'arrêt.
func Failed(t store.Ticket, msg string) store.Ticket {
	t.Error, t.Motive = msg, store.MotiveRetry
	if t.Retries < MaxRetries {
		t.Retries++
		t.State = "idle"
		return t
	}
	t.State = "failed"
	return t
}

// Validate applique la validation de l'utilisateur à un point d'arrêt.
func Validate(t store.Ticket) (store.Ticket, error) {
	if t.State != "validation" {
		return t, ErrNotWaiting
	}
	switch t.Step {
	case "specification":
		if AtMockupStop(t) {
			// The cause is kept: the architecture still to be written belongs to the same cycle.
			return to(t, "architecte"), nil
		}
		return develop(t), nil
	case "recette":
		t.Agent, t.Step, t.State = "", "integration", "idle"
		return t, nil
	}
	return t, ErrNotWaiting
}

// RequestChange applique une demande de modification à un arrêt de la spécification : maquette ou architecture.
// hasDesign dit si la fiche a une partie design. stale liste les parties en aval, à effacer puis refaire.
func RequestChange(t store.Ticket, part, comment string, hasDesign bool) (next store.Ticket, stale []string, err error) {
	if t.Step != "specification" || t.State != "validation" {
		return t, nil, ErrNotWaiting
	}
	comment = strings.TrimSpace(comment)
	if comment == "" {
		return t, nil, errors.New("le commentaire est obligatoire")
	}
	var agent string
	switch part {
	case "spec":
		agent, stale = "analyste", []string{"design", "architecture"}
	case "design":
		if !hasDesign {
			return t, nil, fmt.Errorf("%w : ce ticket n'a pas de design", ErrBadPart)
		}
		agent, stale = "designer", []string{"architecture"}
	case "architecture":
		if AtMockupStop(t) {
			return t, nil, ErrNoArchitecture
		}
		agent = "architecte"
	default:
		return t, nil, fmt.Errorf("%w : %q", ErrBadPart, part)
	}
	t = to(t, agent)
	t.Cause = store.CauseChange
	t.Feedback, t.FeedbackFrom = comment, "spec"
	return t, stale, nil
}

// SendBack renvoie le ticket au Développeur, depuis le second point d'arrêt ou depuis le point d'arrêt
// « Fichiers de CI modifiés », ou d'un ticket arrêté à l'intégration faute de commit.
func SendBack(t store.Ticket, comment string) (store.Ticket, error) {
	from := ""
	switch {
	case t.Step == "recette" && t.State == "validation":
		from = "recette"
	case t.State == "cifiles":
		from = "cifiles"
	case IsNoCommit(t):
		from = "nocommit"
	default:
		return t, ErrNotWaiting
	}
	comment = strings.TrimSpace(comment)
	if comment == "" {
		return t, errors.New("le commentaire est obligatoire")
	}
	t = to(t, "developpeur")
	t.Feedback, t.FeedbackFrom, t.Error = comment, from, ""
	t.Cause = store.CauseUser
	t.HeldAgent, t.HeldCause = "", ""
	// After a user send back, the next review covers the whole diff and the next recette checks every criterion.
	t.ReviewedSHA, t.TestedSHA = "", ""
	if from == "nocommit" {
		t.CIFix, t.FixBase, t.Retries = false, "", 0
	}
	return t, nil
}

// StopForCIFiles arrête le ticket parce que ses commits modifient la configuration de la CI.
// hash est l'empreinte du diff de ces fichiers, files leur liste lisible. Le mode autonome ne saute pas cet arrêt.
func StopForCIFiles(t store.Ticket, hash, files string) store.Ticket {
	t.State, t.CIPending = "cifiles", hash
	t.Error = "Fichiers de CI modifiés : " + files
	return t
}

// AllowCIFiles applique l'autorisation de l'utilisateur : ce contenu précis des fichiers de CI est accepté.
func AllowCIFiles(t store.Ticket) (store.Ticket, error) {
	if t.State != "cifiles" {
		return t, ErrNotWaiting
	}
	t.CIApproved, t.State, t.Error = t.CIPending, "idle", ""
	return t, nil
}

// Retry relance un ticket arrêté, relances automatiques remises à zéro.
func Retry(t store.Ticket) (store.Ticket, error) {
	if t.State != "failed" {
		return t, ErrNotWaiting
	}
	t.State, t.Error, t.Retries, t.Motive = "idle", "", 0, store.MotiveRetry
	return t, nil
}
