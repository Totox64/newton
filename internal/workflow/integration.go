package workflow

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"newton/internal/forge"
	"newton/internal/store"
)

const (
	// NoCIGrace : sans aucun contrôle signalé après ce délai, la PR est fusionnée comme un projet sans CI.
	NoCIGrace = 3 * time.Minute
	// CIPoll : délai minimal entre deux lectures de l'état d'une PR.
	CIPoll = 30 * time.Second
	// MaxCIFailures : échecs de CI de suite sur la même erreur avant d'arrêter le ticket.
	MaxCIFailures = 3
	// CIStuck : une CI « en attente » plus longtemps que ce délai arrête le ticket.
	CIStuck = 2 * time.Hour
)

// Decision est ce que Newton fait d'une PR après avoir lu son état.
type Decision int

const (
	Wait          Decision = iota // la CI tourne encore
	Merge                         // CI verte : fusionner
	MergeNoCI                     // aucun contrôle : fusionner, le projet est sans CI
	Red                           // un contrôle a échoué : retour au Développeur
	Conflicting                   // conflit avec la branche principale : retour au Développeur
	MergedOutside                 // fusionnée hors de Newton : nettoyer
	Closed                        // fermée hors de Newton : arrêter le ticket
	Stuck                         // la CI attend depuis trop longtemps : arrêter le ticket
	Rerun                         // first failure on this commit: run the failed checks again
)

func (d Decision) String() string {
	return [...]string{"Wait", "Merge", "MergeNoCI", "Red", "Conflicting", "MergedOutside", "Closed", "Stuck", "Rerun"}[d]
}

// Decide choisit quoi faire d'une PR. sinceOpen est le temps écoulé depuis l'ouverture ou la mise à jour de la PR.
func Decide(s forge.Status, sinceOpen time.Duration) Decision {
	switch {
	case s.State == "MERGED":
		return MergedOutside
	case s.State == "CLOSED":
		return Closed
	case s.Mergeable == "CONFLICTING":
		return Conflicting
	// Tant qu'un contrôle tourne, on attend, même si un autre a déjà échoué : les journaux d'une exécution
	// en cours sont illisibles, et l'échec ne serait connu qu'en partie.
	case slices.ContainsFunc(s.Checks, func(c forge.Check) bool { return c.Bucket == "pending" }):
		return waitOrStuck(sinceOpen)
	case slices.ContainsFunc(s.Checks, failed):
		return Red
	case s.Mergeable == "UNKNOWN":
		return waitOrStuck(sinceOpen)
	case len(s.Checks) == 0 && sinceOpen < NoCIGrace && !s.NoCI:
		return Wait
	case len(s.Checks) == 0:
		return MergeNoCI
	}
	return Merge
}

// DecideRerun corrects the decision of Decide with the CI rerun noted on the ticket: the first failure on a commit
// is rerun, and while a rerun is waiting, what GitHub still shows of the old run is not taken as its outcome.
func DecideRerun(t store.Ticket, s forge.Status, d Decision, sinceOpen time.Duration) Decision {
	switch {
	case t.CIRerunChecks != "" && t.CIRerunSHA == s.HeadSHA && (d == Red || d == Merge || d == MergeNoCI) && !rerunSettled(t, s):
		return waitOrStuck(sinceOpen)
	case d == Red && t.CIRerunSHA != s.HeadSHA:
		return Rerun
	}
	return d
}

// rerunSettled says whether the checks read are those of the new run: no old link is left (a GitHub Actions rerun
// gives a new job, hence a new link) and every rerun check is back, so that one missing for a moment does not merge.
func rerunSettled(t store.Ticket, s forge.Status) bool {
	for _, old := range t.CIRerunChecks.List() {
		if slices.ContainsFunc(s.Checks, func(c forge.Check) bool { return c.Link == old.Link }) ||
			!slices.ContainsFunc(s.Checks, func(c forge.Check) bool { return c.Name == old.Name }) {
			return false
		}
	}
	return true
}

// waitOrStuck attend la CI, mais pas indéfiniment.
func waitOrStuck(sinceOpen time.Duration) Decision {
	if sinceOpen >= CIStuck {
		return Stuck
	}
	return Wait
}

func failed(c forge.Check) bool { return c.Bucket == "fail" || c.Bucket == "cancel" }

// RerunChecks is what a ticket remembers of the checks a rerun was asked for: the failed ones.
func RerunChecks(checks []forge.Check) store.CIRerunChecks {
	var out []store.CIRerunCheck
	for _, c := range checks {
		if failed(c) {
			out = append(out, store.CIRerunCheck{Name: c.Name, Link: c.Link})
		}
	}
	return store.NewCIRerunChecks(out)
}

// CISignature résume un échec de CI : les noms des contrôles en échec, triés.
func CISignature(checks []forge.Check) string {
	var names []string
	for _, c := range checks {
		if failed(c) {
			names = append(names, c.Name)
		}
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}

// OpenedPR note la PR ouverte ou mise à jour : Newton attend maintenant sa CI.
// Une PR nouvelle remet les relances à zéro (une par étape réussie) ; la reprise de la même PR après un
// échec de fusion ou de lecture ne le fait pas, sinon l'échec se répéterait sans fin.
func OpenedPR(t store.Ticket, pr forge.PR, now int64) store.Ticket {
	if pr.Number != t.PRNumber {
		t.Retries = 0
	}
	t.PRNumber, t.PRURL, t.CISince, t.State = pr.Number, pr.URL, now, "ci"
	return t
}

// fix renvoie le ticket au Développeur pour corriger un échec de CI ou un conflit : le Relecteur relira
// le correctif seul, à partir de head, puis le ticket retournera à la CI sans refaire la recette.
func fix(t store.Ticket, from, feedback, head string) store.Ticket {
	t = to(t, "developpeur")
	t.CIFix, t.FixBase, t.Feedback, t.FeedbackFrom = true, head, feedback, from
	t.CIRerunChecks = "" // a pending rerun has no outcome any more
	t.Cause = store.CauseConflict
	if from == "ci" {
		t.Cause = store.CauseCI
	}
	return t
}

// count tient le filet des retours d'intégration : le même échec de suite est compté, un autre remet à un.
func count(t store.Ticket, signature string) store.Ticket {
	if signature == t.CISignature {
		t.CIFailures++
	} else {
		t.CIFailures, t.CISignature = 1, signature
	}
	return t
}

// CIRed applique un échec de CI. Ce retour ne compte pas dans le plafond des allers-retours ;
// le filet est séparé : MaxCIFailures échecs de suite sur la même erreur arrêtent le ticket.
func CIRed(t store.Ticket, logs, signature, head string) store.Ticket {
	t = fix(count(t, signature), "ci", logs, head)
	if t.CIFailures >= MaxCIFailures {
		t.State = "failed"
		t.Error = fmt.Sprintf("La CI a échoué %d fois de suite sur la même erreur (%s).", MaxCIFailures, signature)
	}
	return t
}

// Conflict renvoie le ticket au Développeur pour intégrer la branche principale. Le même filet s'applique :
// un conflit que l'agent ne sait pas résoudre arrête le ticket au lieu de consommer des tokens sans fin.
func Conflict(t store.Ticket, base, head string) store.Ticket {
	t = fix(count(t, conflictSignature(base)), "conflit", fmt.Sprintf("La branche est en conflit avec origin/%[1]s. "+
		"Intègre origin/%[1]s dans la branche du ticket (fusion ou rebase), résous les conflits, vérifie que les tests passent et commite.", base), head)
	return stopRepeatedConflict(t, base)
}

// NeedsMergeCheck says whether the ticket is about to start a review or an acceptance test whose branch must first be
// checked against the main branch: reached in the ordinary course, so that neither a run already started nor the fix
// of a CI failure or of a conflict found at integration is checked.
func NeedsMergeCheck(t store.Ticket) bool {
	return (t.Agent == "relecteur" || t.Agent == "testeur") && t.State == "idle" && t.Branch != "" && !t.CIFix &&
		t.Motive == store.MotiveNormal
}

// EarlyConflict sends the ticket to the Developer because its branch conflicts with the main branch before the review
// or the acceptance test. Unlike Conflict, the ticket then goes on its ordinary way: HeldAgent and HeldCause keep
// what it was about to do. It shares the count of conflicts in a row with Conflict, and is not a round trip.
func EarlyConflict(t store.Ticket, base string) store.Ticket {
	t = count(t, conflictSignature(base))
	// Kept from the first conflict when another one follows before the ticket got back to its way.
	if t.HeldAgent == "" {
		t.HeldAgent, t.HeldCause = t.Agent, t.Cause
	}
	t = to(t, "developpeur")
	t.Cause = store.CauseEarlyConflict
	return stopRepeatedConflict(t, base)
}

func conflictSignature(base string) string { return "conflit avec origin/" + base }

// stopRepeatedConflict stops the ticket after MaxCIFailures conflicts in a row, early or not.
func stopRepeatedConflict(t store.Ticket, base string) store.Ticket {
	if t.CIFailures >= MaxCIFailures {
		t.State = "failed"
		t.Error = fmt.Sprintf("Le ticket est revenu en conflit avec origin/%s %d fois de suite : l'agent n'arrive pas à le résoudre.", base, MaxCIFailures)
	}
	return t
}

// Merged termine le ticket : sa PR est fusionnée et son espace de travail supprimé.
func Merged(t store.Ticket) store.Ticket {
	t.Step, t.State, t.Agent, t.Branch, t.Error = "termine", "idle", "", "", ""
	return t
}

// ClosedOutside arrête le ticket dont la PR a été fermée sans Newton. « Relancer » ouvrira une nouvelle PR.
func ClosedOutside(t store.Ticket) store.Ticket {
	t.State = "failed"
	t.Error = fmt.Sprintf("La PR #%d a été fermée hors de Newton.", t.PRNumber)
	t.PRNumber, t.PRURL = 0, ""
	t.CIRerunChecks = ""
	return t
}

// NoCommitPrefix commence le message d'un ticket arrêté à l'intégration faute de commit.
const NoCommitPrefix = "Le ticket n'a produit aucun commit"

// NoCommit arrête le ticket qui arrive à l'intégration sans aucun commit.
func NoCommit(t store.Ticket, base string) store.Ticket {
	t.State = "failed"
	t.Error = fmt.Sprintf("%s par rapport à %s.", NoCommitPrefix, base)
	return t
}

// IsNoCommit dit si le ticket est arrêté à l'intégration faute de commit : il peut être renvoyé au Développeur.
func IsNoCommit(t store.Ticket) bool {
	return t.Step == "integration" && t.State == "failed" && strings.HasPrefix(t.Error, NoCommitPrefix)
}

// StuckCI arrête le ticket dont la CI attend depuis plus de CIStuck, sans relance automatique.
func StuckCI(t store.Ticket) store.Ticket {
	t.State = "failed"
	t.Error = fmt.Sprintf("La CI attend depuis plus de %d heures sans résultat. Causes probables : aucun runner disponible "+
		"(runner auto-hébergé absent) ou un environnement qui attend une approbation. Vérifie la PR %s, puis relance.",
		int(CIStuck.Hours()), t.PRURL)
	return t
}

var prTitleRe = regexp.MustCompile(`^(feat|fix|perf|refactor|docs|test|ci|build|chore)(\([a-z0-9]+(-[a-z0-9]+)*\))?: (\S.*)$`)

// validPRTitle dit si title a la forme « type(scope): description » attendue, sans le numéro du ticket id.
func validPRTitle(title string, id int64) bool {
	m := prTitleRe.FindStringSubmatch(title)
	if m == nil {
		return false
	}
	desc := m[4]
	if r, _ := utf8.DecodeRuneInString(desc); unicode.IsUpper(r) || strings.HasSuffix(desc, ".") {
		return false
	}
	num := strconv.FormatInt(id, 10)
	if regexp.MustCompile(`#` + num + `(\D|$)`).MatchString(title) {
		return false
	}
	if rest, ok := strings.CutPrefix(desc, num); ok && (rest == "" || rest[0] < '0' || rest[0] > '9') {
		return false
	}
	return true
}

// PRTitle est le titre de la PR du ticket : la proposition du Développeur si elle est valide,
// sinon un titre de secours « feat: … » (feature) ou « fix: … » (bug) fait du titre du ticket.
func PRTitle(t store.Ticket) string {
	if p := strings.TrimSpace(t.PRTitle); validPRTitle(p, t.ID) {
		return p
	}
	typ := "fix"
	if t.Kind == "feature" {
		typ = "feat"
	}
	desc := strings.Join(strings.Fields(t.Title), " ")
	desc = strings.TrimSpace(strings.TrimRight(desc, "."))
	if r, n := utf8.DecodeRuneInString(desc); r != utf8.RuneError {
		desc = string(unicode.ToLower(r)) + desc[n:]
	}
	return typ + ": " + desc
}
