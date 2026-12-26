// Package mesures porte la commande « newton mesures » : la lecture seule des mesures de l'instance par les agents.
// L'analyse des arguments (query.go), la réponse (answer.go), la mise en forme (render.go) et le client (client.go).
package mesures

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"newton/internal/agents"
)

// Vues de la commande.
const (
	ViewJournal    = "journal"
	ViewExecutions = "executions"
	ViewCommandes  = "commandes"
	ViewUsage      = "usage"
	ViewTokens     = "tokens"
)

// Regroupements de la vue tokens.
const (
	ByAgent  = "agent"
	ByEtape  = "etape"
	ByModele = "modele"
	ByProjet = "projet"
	ByCause  = "cause"
	ByMotif  = "motif"
)

// DefaultPeriod est la période lue sans --depuis ; DefaultLimit le nombre de lignes de détail sans --limite.
const (
	DefaultPeriod = 7 * 24 * time.Hour
	DefaultLimit  = 50
)

// CurrentProject est la valeur de --projet qui désigne le projet de l'exécution qui appelle.
const CurrentProject = "courant"

// Usage est le mode d'emploi court.
const Usage = `usage : newton mesures <vue> [options]   (lecture seule, instance qui a lancé l'agent)
vues :
  journal      événements techniques : nombre par type, puis date, type et identifiants
  executions   exécutions d'agents : nombre par état, puis détail, tokens, coût, cause et motif du lancement
  commandes    mesures des commandes : durée, RAM, CPU, attente, poids et son origine
  usage        usage de l'interface : actions par écran et par action, refusées, clics
               clics_moyen : clics de parcours, tout ce qui a été cliqué depuis l'action précédente.
               clics_ecran_moyen : clics sur l'écran, depuis la dernière ouverture d'écran.
  tokens       totaux par agent, étape, modèle, projet, cause ou motif : cache, allers-retours, relances
               cause : le cycle de travail (premiere, relecteur, testeur, ci, conflit, conflit anticipé,
               discussion, utilisateur, modification, hors ticket, inconnue). motif : ce qui a lancé l'exécution (normal, question, relance, reprise, inconnu).
options :
  --depuis X, --jusqu-a X   période : date AAAA-MM-JJ ou RFC 3339 (UTC), ou durée en arrière (24h, 7j) ; défaut : 7 derniers jours
  --projet <id|courant>     un projet (courant : celui de l'exécution qui appelle)
  --agent <nom>             un agent (analyste… eclaireur, auditeur) ; pas pour usage
  --par agent|etape|modele|projet|cause|motif   regroupement de tokens (défaut agent)
  --limite N                lignes de détail au plus (défaut 50)
  --json                    sortie JSON compacte
  --aide                    ce mode d'emploi
Ne donne jamais de token, de secret, de texte saisi, de cause d'échec, de message du journal ni de texte de commande.`

// ErrView : la vue manque ou est inconnue ; l'appelant rend alors le mode d'emploi.
var ErrView = errors.New("vue manquante ou inconnue")

// Query est une demande analysée.
type Query struct {
	View      string
	From, To  time.Time
	ProjectID int64 // 0 : tous
	Current   bool  // --projet courant
	Agent     string
	By        string
	Limit     int
	JSON      bool
	Help      bool
}

var views = []string{ViewJournal, ViewExecutions, ViewCommandes, ViewUsage, ViewTokens}

var durationRe = regexp.MustCompile(`^([0-9]+)(h|j)$`)

// parseTime lit une borne de période : date AAAA-MM-JJ (minuit UTC), RFC 3339, ou durée en arrière.
func parseTime(v string, now time.Time) (time.Time, error) {
	if m := durationRe.FindStringSubmatch(v); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n > 100000 {
			return time.Time{}, fmt.Errorf("durée illisible : %q", v)
		}
		unit := time.Hour
		if m[2] == "j" {
			unit = 24 * time.Hour
		}
		return now.Add(-time.Duration(n) * unit), nil
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("date illisible : %q (attendu AAAA-MM-JJ, RFC 3339, ou une durée comme 24h ou 7j)", v)
}

// Parse analyse les arguments de la commande (sans son nom). Fonction pure : now donne la période par défaut.
func Parse(args []string, now time.Time) (Query, error) {
	now = now.UTC()
	q := Query{Limit: DefaultLimit}
	var depuis, jusqua, projet, par string
	var hasDepuis, hasJusqua, hasPar bool
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			if q.View != "" {
				return q, fmt.Errorf("argument inattendu : %q", a)
			}
			q.View = a
			continue
		}
		name, val, hasVal := strings.Cut(a, "=")
		switch name {
		case "--json", "--aide":
			if hasVal {
				return q, fmt.Errorf("l'option %s ne prend pas de valeur", name)
			}
			if name == "--json" {
				q.JSON = true
			} else {
				q.Help = true
			}
			continue
		case "--depuis", "--jusqu-a", "--projet", "--agent", "--par", "--limite":
		default:
			return q, fmt.Errorf("option inconnue : %s", name)
		}
		if !hasVal {
			if i+1 >= len(args) {
				return q, fmt.Errorf("l'option %s attend une valeur", name)
			}
			i++
			val = args[i]
		}
		switch name {
		case "--depuis":
			depuis, hasDepuis = val, true
		case "--jusqu-a":
			jusqua, hasJusqua = val, true
		case "--projet":
			projet = val
		case "--agent":
			q.Agent = val
		case "--par":
			par, hasPar = val, true
		case "--limite":
			n, err := strconv.Atoi(val)
			if err != nil || n <= 0 {
				return q, fmt.Errorf("--limite attend un entier supérieur à 0 : %q", val)
			}
			q.Limit = n
		}
	}
	if q.Help {
		return q, nil
	}
	if q.View == "" {
		return q, fmt.Errorf("%w : indiquer une vue parmi %s", ErrView, strings.Join(views, ", "))
	}
	known := false
	for _, v := range views {
		known = known || v == q.View
	}
	if !known {
		return q, fmt.Errorf("%w : %q (vues : %s)", ErrView, q.View, strings.Join(views, ", "))
	}
	q.To = now
	q.From = now.Add(-DefaultPeriod)
	var err error
	if hasJusqua {
		if q.To, err = parseTime(jusqua, now); err != nil {
			return q, fmt.Errorf("--jusqu-a : %w", err)
		}
	}
	if hasDepuis {
		if q.From, err = parseTime(depuis, now); err != nil {
			return q, fmt.Errorf("--depuis : %w", err)
		}
	} else if hasJusqua {
		q.From = q.To.Add(-DefaultPeriod)
	}
	if !q.From.Before(q.To) {
		return q, fmt.Errorf("la période est vide : le début (%s) doit précéder la fin (%s)", q.From.Format(time.RFC3339), q.To.Format(time.RFC3339))
	}
	switch {
	case projet == "":
	case projet == CurrentProject:
		q.Current = true
	default:
		id, err := strconv.ParseInt(projet, 10, 64)
		if err != nil || id <= 0 {
			return q, fmt.Errorf("--projet attend un identifiant de projet ou %q : %q", CurrentProject, projet)
		}
		q.ProjectID = id
	}
	if q.Agent != "" {
		if q.View == ViewUsage {
			return q, errors.New("--agent n'a pas de sens pour la vue usage")
		}
		ok := q.Agent == "eclaireur" || q.Agent == "auditeur"
		for _, n := range agents.Names() {
			ok = ok || n == q.Agent
		}
		if !ok {
			return q, fmt.Errorf("agent inconnu : %q (agents : %s, eclaireur, auditeur)", q.Agent, strings.Join(agents.Names(), ", "))
		}
	}
	if hasPar && q.View != ViewTokens {
		return q, errors.New("--par ne s'applique qu'à la vue tokens")
	}
	if q.View == ViewTokens {
		q.By = ByAgent
		if hasPar {
			switch par {
			case ByAgent, ByEtape, ByModele, ByProjet, ByCause, ByMotif:
				q.By = par
			default:
				return q, fmt.Errorf("--par attend agent, etape, modele, projet, cause ou motif : %q", par)
			}
		}
	}
	return q, nil
}
