package web

import (
	"fmt"
	"html/template"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"newton/internal/store"
)

var funcs = template.FuncMap{
	"percent":  percent,
	"duration": duration,
	"runCost":  runCost,
	"clock":    clock,
	"step":     func(s string) string { return label(stepLabels, s) },
	// pathSegment encode un nom de fichier pour un lien : « # », « ? » et « % » restent dans le nom.
	"pathSegment":  url.PathEscape,
	"shotGrid":     func(ticket int64, names []string) shotList { return shotList{ticket, names} },
	"mergeMethods": func() []string { return store.MergeMethods },
	"launchStatus": launchStatus,
	"short": func(sha string) string {
		if len(sha) > 7 {
			return sha[:7]
		}
		return sha
	},
	"created":   func(n int) string { return plural(n, "proposition créée", "propositions créées") },
	"discarded": func(n int) string { return plural(n, "écartée", "écartées") },
	// Counts of the audit: zero is written « aucun(e) ».
	"keptCandidates": func(n int) string {
		return counted(n, "aucun candidat gardé", "candidat gardé", "candidats gardés")
	},
	"foundCandidates": func(n int) string {
		return counted(n, "aucun candidat trouvé", "candidat trouvé", "candidats trouvés")
	},
	"keptForNext":  func(n int) string { return counted(n, "aucune gardée", "gardée", "gardées") },
	"droppedCount": func(n int) string { return counted(n, "aucune écartée", "écartée", "écartées") },
	// Counts of a selection alone, which speaks of candidates.
	"droppedCandidates": func(n int) string { return counted(n, "aucun écarté", "écarté", "écartés") },
	"reserveCandidates": func(n int) string { return plural(n, "candidat", "candidats") },
	"reservedCount": func(n int) string {
		if n == 0 {
			return "aucun"
		}
		return strconv.Itoa(n)
	},
	"pastAudits":     func(n int) string { return plural(n, "audit précédent", "audits précédents") },
	"otherShots":     func(n int) string { return plural(n, "autre capture", "autres captures") },
	"runCount":       func(n int) string { return plural(n, "exécution", "exécutions") },
	"alreadyCreated": func(n int) string { return plural(n, "proposition déjà créée", "propositions déjà créées") },
	"sum":            func(a, b int) int { return a + b },
	"capitalize":     capitalize,
	"runState":       func(s string) string { return label(runLabels, s) },
	"agent":          agentName,
	"status":         ticketStatus,
	"tokens":         tokens,
	"markdown":       markdown,
	"partMarkdown":   partMarkdown,
	"agentDe":        agentDe,
	"number":         number,
	"articleLe":      articleLe,
	"when":           when,
	"mergeDay":       mergeDay,
	"day":            day,
	"hour":           hour,
}

// counted is plural with a word for zero.
func counted(n int, zero, one, many string) string {
	if n == 0 {
		return zero
	}
	return plural(n, one, many)
}

var runLabels = map[string]string{
	"running": "en cours", "done": "terminé", "question": "question", "failed": "échec",
	"interrupted": "interrompu", "quota": "quota atteint", "refused": "échec",
}

var stepLabels = map[string]string{
	"propositions": "Propositions", "backlog": "Backlog", "specification": "Spécification", "developpement": "Développement",
	"revue": "Revue", "recette": "Recette", "integration": "Intégration", "termine": "Terminé",
}

var agentNames = map[string]string{
	"analyste": "Analyste", "designer": "Designer", "architecte": "Architecte",
	"developpeur": "Développeur", "relecteur": "Relecteur", "testeur": "Testeur", "eclaireur": "Éclaireur", "auditeur": "Auditeur",
}

func label(m map[string]string, key string) string {
	if v, ok := m[key]; ok {
		return v
	}
	return key
}

func agentName(key string) string { return label(agentNames, key) }

// number is the rank of the element of a list at index i, counting from 1.
func number(i int) int { return i + 1 }

// agentDe écrit « de l'Analyste », « du Développeur »…
func agentDe(key string) string {
	name := agentName(key)
	switch {
	case name == "":
		return "de l'agent"
	case strings.ContainsRune("AEIOUYaeiouy", rune(name[0])):
		return "de l'" + name
	}
	return "du " + name
}

// ticketStatus dit en clair où en est un ticket.
func ticketStatus(t store.Ticket) string {
	switch {
	case t.Step == store.StepPropositions:
		return "À valider ou rejeter"
	case t.State == "running" && t.Step == "integration":
		return "intégration en cours"
	case t.State == "running":
		return "en cours — " + agentName(t.Agent)
	case t.Paused && t.Step != "termine":
		return "en pause"
	case t.State == "question" && t.OpenQuestions > 1:
		return severalQuestions(t.OpenQuestions)
	case t.State == "question":
		return "question"
	case t.State == "cifiles":
		return "fichiers de CI à autoriser"
	case t.State == "validation":
		return "attend ta validation"
	case t.State == "failed":
		return "arrêté"
	case t.Step == "termine":
		return "fusionné"
	case t.Step == "integration" && t.State == "ci":
		switch {
		case t.PRReady != "" && t.AutoMergeRefusal != "":
			return "à fusionner à la main"
		case t.PRReady != "":
			return "attend la fusion par GitHub"
		case t.CIRerunChecks != "":
			return "CI relancée"
		}
		return "CI en cours"
	case t.Step == "integration":
		return "prêt pour l'intégration"
	}
	return "en attente"
}

// percent affiche une part de 0 à 1 en pourcentage entier : 0.05 → "5 %".
func percent(v float64) string { return fmt.Sprintf("%d %%", int(math.Round(v*100))) }

// duration affiche des millisecondes : 65000 → "1 min 05 s", 5672 → "6 s".
func duration(ms int64) string {
	sec := int64(math.Round(float64(ms) / 1000))
	if sec < 60 {
		return fmt.Sprintf("%d s", sec)
	}
	return fmt.Sprintf("%d min %02d s", sec/60, sec%60)
}

// cost affiche un coût en dollars à la française : 0.1234 → "0,12 $".
func cost(usd float64) string {
	return strings.Replace(fmt.Sprintf("%.2f $", usd), ".", ",", 1)
}

// runCost writes the cost of one run, according to its kind.
func runCost(usd float64, kind string) string {
	switch kind {
	case store.CostUnknown:
		return "inconnu"
	case store.CostMinimum:
		return "au moins " + cost(usd)
	}
	return cost(usd)
}

// totalCost writes the sum of the costs of runs, of which unknown have no known cost and minimum only a minimum.
func totalCost(usd float64, runs, unknown, minimum int64) string {
	if runs > 0 && unknown == runs {
		return "inconnu"
	}
	if n := unknown + minimum; n > 0 {
		return "au moins " + cost(usd) + " (" + plural(int(n), "coût inconnu", "coûts inconnus") + ")"
	}
	return cost(usd)
}

// tokens affiche les tokens d'une exécution : entrée (cache compris) / sortie.
func tokens(r store.Run) string {
	return fmt.Sprintf("%d / %d", r.InputTokens+r.CacheReadTokens+r.CacheCreationTokens, r.OutputTokens)
}

// articleLe écrit « L'Analyste », « Le Développeur »…
func articleLe(name string) string {
	if name != "" && strings.ContainsRune("AEIOUYaeiouy", rune(name[0])) {
		return "L'" + name
	}
	return "Le " + name
}

// when affiche un instant : "20/12 22:07", ou un tiret s'il est inconnu.
func when(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("02/01 15:04")
}

// hour affiche l'heure d'un instant : "14:05".
func hour(unix int64) string { return time.Unix(unix, 0).Format("15:04") }

// mergeDay writes the day of a merge, given in Unix seconds, with its year.
func mergeDay(unix int64) string { return time.Unix(unix, 0).Format("02/01/2006") }

// clock affiche une heure de réinitialisation, ou un tiret si elle est inconnue.
func clock(unix int64) string {
	if unix == 0 {
		return "—"
	}
	return time.Unix(unix, 0).Format("02/01 15:04")
}

// launchStatus dit où en est la fiche de lancement d'un projet.
func launchStatus(p store.Project) string {
	switch p.LaunchState {
	case "running":
		return "en cours d'écriture par l'Éclaireur"
	case "failed":
		return "l'Éclaireur a échoué"
	case "done":
		if p.LaunchUpdatedAt.IsZero() {
			return "écrite"
		}
		return "écrite " + when(p.LaunchUpdatedAt)
	}
	if p.LaunchSheet != "" {
		return "à réécrire, l'Éclaireur va s'en charger"
	}
	return "pas encore écrite, l'Éclaireur va s'en charger"
}

// decimal écrit un nombre à la française, avec une décimale : 18.4 → "18,4".
func decimal(v float64) string { return strings.Replace(fmt.Sprintf("%.1f", v), ".", ",", 1) }

// megabytes affiche une mémoire en Mo, milliers séparés : 2147483648 → "2 048 Mo". Sous 1 Mo : "< 1 Mo".
func megabytes(b int64) string {
	mb := int64(math.Round(float64(b) / (1 << 20)))
	if mb < 1 {
		return "< 1 Mo"
	}
	s := fmt.Sprint(mb)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + " " + s[i:]
	}
	return s + " Mo"
}
