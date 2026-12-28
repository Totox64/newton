package store

import (
	"database/sql"
	"fmt"
	"time"
)

// Écrans des données d'usage (liste fermée, reprise par une contrainte de la table).
const (
	ScreenATraiter = "a_traiter"
	ScreenProjets  = "projets"
	ScreenKanban   = "kanban"
	ScreenFiche    = "fiche"
	ScreenJournal  = "journal"
	ScreenReglages = "reglages"
	ScreenMesures  = "mesures"
)

// Actions des données d'usage (liste fermée, reprise par une contrainte de la table).
const (
	ActOuvrirEcran           = "ouvrir_ecran"
	ActOuvrirPiece           = "ouvrir_piece"
	ActOuvrirPR              = "ouvrir_pr"
	ActCreerProjet           = "creer_projet"
	ActCreerTicket           = "creer_ticket"
	ActRepondre              = "repondre"
	ActValider               = "valider"
	ActDemanderModification  = "demander_modification"
	ActRenvoyer              = "renvoyer"
	ActRelancer              = "relancer"
	ActAutoriserCI           = "autoriser_ci"
	ActMettreEnPause         = "mettre_en_pause"
	ActReprendre             = "reprendre"
	ActReglerAutonomeTicket  = "regler_autonome_ticket"
	ActPasserPremier         = "passer_premier"
	ActAnnuler               = "annuler"
	ActReglerAutonomeProjet  = "regler_autonome_projet"
	ActReglerFusion          = "regler_fusion"
	ActRefaireFicheLancement = "refaire_fiche_lancement"
	ActReglerPoids           = "regler_poids"
	ActReglerPartMachine     = "regler_part_machine"
	ActReglerLimiteAgents    = "regler_limite_agents"
	ActAjouterAbonnement     = "ajouter_abonnement"
	ActTesterAbonnement      = "tester_abonnement"
	ActRemplacerToken        = "remplacer_token"
	ActValiderProposition    = "valider_proposition"
	ActRejeterProposition    = "rejeter_proposition"
	ActLancerAudit           = "lancer_audit"
	ActRelancerAudit         = "relancer_audit"
	ActAbandonnerAudit       = "abandonner_audit"
	ActLancerSelection       = "lancer_selection"
	ActReglerMajAuto         = "regler_maj_auto"
	ActLancerMaj             = "lancer_maj"
	ActReprendreLancements   = "reprendre_lancements"
	ActReordonner            = "reordonner"
	ActReglerPrioTicket      = "regler_prio_ticket"
	ActEcarterDefaut         = "ecarter_defaut"
	ActModifierDemande       = "modifier_demande"
	ActTraiterDefautIci      = "traiter_defaut_ici"
	ActRetirerRapprochement  = "retirer_rapprochement"
)

// Résultats d'une action.
const (
	UsageAcceptee = "acceptee"
	UsageRefusee  = "refusee"
)

// UsageRetention est la durée de conservation des données d'usage. Elles sont purgées par Newton (voir PurgeUsage).
const UsageRetention = 90 * 24 * time.Hour

// UsageUnknown est la valeur de Rank et de Clicks quand le navigateur ne les a pas donnés : NULL en base,
// « inconnu » et non zéro.
const UsageUnknown = -1

// Usage est une action de l'utilisateur dans l'interface. Part, Journey vides, ProjectID et TicketID à 0 veulent dire
// « aucun » (NULL en base). Aucune valeur ne vient d'un texte saisi : tout est issu de listes fermées ou de nombres.
type Usage struct {
	ID                  int64
	At                  time.Time
	Screen, Part        string
	Action, Result      string
	ProjectID, TicketID int64
	Journey             string
	Rank, Clicks        int // UsageUnknown si inconnu
}

// UsageCount est un nombre d'occurrences pour un nom d'action ou d'écran.
type UsageCount struct {
	Name string
	N    int64
}

func nullStr(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func nullNeg(v int) any {
	if v < 0 {
		return nil
	}
	return v
}

// AddUsage enregistre une action. Une date nulle prend l'heure courante ; le projet est déduit du ticket quand il
// n'est pas donné. La base refuse un écran, une partie, une action ou un résultat hors liste.
// L'écriture ne compte pas dans Changes.
func (s *Store) AddUsage(u Usage) error {
	at := now()
	if !u.At.IsZero() {
		at = u.At.UTC().Format(time.RFC3339)
	}
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	if u.ProjectID == 0 && u.TicketID != 0 {
		s.db.QueryRow(`SELECT project_id FROM tickets WHERE id = ?`, u.TicketID).Scan(&u.ProjectID)
	}
	res, err := s.db.Exec(`INSERT INTO usage_actions (at, screen, part, action, result, project_id, ticket_id, journey, rank, clicks)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		at, u.Screen, nullStr(u.Part), u.Action, u.Result, nullID(u.ProjectID), nullID(u.TicketID), nullStr(u.Journey), nullNeg(u.Rank), nullNeg(u.Clicks))
	if err == nil {
		s.countUsage(res)
	}
	return mapErr(err)
}

// countUsage retranche de Changes les lignes que l'écriture d'usage vient de modifier. Le compte vient de la
// requête elle-même (la table n'a ni trigger ni cascade) : une écriture d'un autre appelant, faite en même temps,
// n'y est jamais mêlée. Appelée sous usageMu.
func (s *Store) countUsage(res sql.Result) {
	if n, err := res.RowsAffected(); err == nil {
		s.usageChanges += n
	}
}

// PurgeUsage supprime les actions antérieures à la date donnée et rend leur nombre. Elle ne touche que `usage_actions`.
func (s *Store) PurgeUsage(before time.Time) (int64, error) {
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	res, err := s.db.Exec(`DELETE FROM usage_actions WHERE at < ?`, before.UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	s.countUsage(res)
	return res.RowsAffected()
}

func (s *Store) usageCounts(query string, from, to time.Time) ([]UsageCount, error) {
	rows, err := s.db.Query(query, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageCount
	for rows.Next() {
		var c UsageCount
		if err := rows.Scan(&c.Name, &c.N); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UsageByAction rend le nombre d'occurrences de chaque action entre deux dates (from compris, to exclu), la plus
// fréquente d'abord. C'est la requête donnée dans la section 13 du design.
func (s *Store) UsageByAction(from, to time.Time) ([]UsageCount, error) {
	return s.usageCounts(`SELECT action, COUNT(*) AS n FROM usage_actions WHERE at >= ? AND at < ? GROUP BY action ORDER BY n DESC`, from, to)
}

// UsageByScreen rend le nombre d'occurrences par écran entre deux dates (from compris, to exclu), le plus fréquent d'abord.
func (s *Store) UsageByScreen(from, to time.Time) ([]UsageCount, error) {
	return s.usageCounts(`SELECT screen, COUNT(*) AS n FROM usage_actions WHERE at >= ? AND at < ? GROUP BY screen ORDER BY n DESC`, from, to)
}

// UsageRows rend toutes les lignes d'usage, de la plus ancienne à la plus récente (pour les tests).
func (s *Store) UsageRows() ([]Usage, error) {
	rows, err := s.db.Query(`SELECT id, at, screen, COALESCE(part, ''), action, result, COALESCE(project_id, 0), COALESCE(ticket_id, 0),
		COALESCE(journey, ''), COALESCE(rank, ?), COALESCE(clicks, ?) FROM usage_actions ORDER BY at, id`, UsageUnknown, UsageUnknown)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Usage
	for rows.Next() {
		var u Usage
		var at string
		if err := rows.Scan(&u.ID, &at, &u.Screen, &u.Part, &u.Action, &u.Result, &u.ProjectID, &u.TicketID, &u.Journey, &u.Rank, &u.Clicks); err != nil {
			return nil, fmt.Errorf("lecture des données d'usage : %w", err)
		}
		u.At, _ = time.Parse(time.RFC3339, at)
		out = append(out, u)
	}
	return out, rows.Err()
}

// screenClicksCTE computes, at read time, the "screen clicks" of each usage row: the clicks made since the last
// screen opening of the same journey, or since the previous action if no screen was opened in between (opening an
// attachment or a PR does not reset the count). It exposes screen_clicks(usage_id, on_screen), to be joined on
// usage_actions.id; on_screen is NULL when the value cannot be computed: unknown journey, rank or clicks, a rank
// missing between the row and its reference, a reference with unknown clicks, or a result that is not positive.
// It has no filter on purpose: period and project apply to the outer query only, so the reference row is found in
// the whole recorded journey.
const screenClicksCTE = `WITH steps AS (
	SELECT journey, rank, action, clicks,
		rank - ROW_NUMBER() OVER w AS gap, -- constant as long as no rank is missing
		MAX(CASE WHEN action NOT IN ('ouvrir_piece', 'ouvrir_pr') THEN rank END)
			OVER (w ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS ref
	FROM (SELECT journey, rank, MIN(action) AS action, MIN(clicks) AS clicks FROM usage_actions
		WHERE journey IS NOT NULL AND rank IS NOT NULL GROUP BY journey, rank)
	WINDOW w AS (PARTITION BY journey ORDER BY rank)
), base AS (
	SELECT s.journey, s.rank, CASE
		WHEN s.ref IS NULL AND s.gap = 0 THEN 0 -- only attachments or PRs since the start of the journey
		WHEN s.gap = r.gap AND r.action = 'ouvrir_ecran' THEN r.clicks
		WHEN s.gap = r.gap AND r.clicks IS NOT NULL THEN 0 END AS start
	FROM steps s LEFT JOIN steps r ON r.journey = s.journey AND r.rank = s.ref
), screen_clicks AS (
	SELECT u.id AS usage_id, CASE WHEN u.clicks > b.start THEN u.clicks - b.start END AS on_screen
	FROM usage_actions u JOIN base b ON b.journey = u.journey AND b.rank = u.rank
)
`

// ActionStat est une action avec son nombre d'occurrences et son nombre moyen de clics. Avg n'est pas valide quand
// tous les clics sont inconnus : « inconnu », pas zéro.
// ScreenAvg is the average of the known screen clicks (see screenClicksCTE), not valid when they are all unknown.
type ActionStat struct {
	Name      string
	N         int64
	Avg       sql.NullFloat64
	ScreenAvg sql.NullFloat64
}

// UsageActionStats rend, par action, le nombre d'occurrences et la moyenne des clics connus entre deux dates
// (from compris, to exclu), la plus fréquente d'abord.
func (s *Store) UsageActionStats(from, to time.Time) ([]ActionStat, error) {
	rows, err := s.db.Query(screenClicksCTE+`SELECT action, COUNT(*) AS n, AVG(clicks), AVG(on_screen)
		FROM usage_actions LEFT JOIN screen_clicks ON usage_id = id WHERE at >= ? AND at < ?
		GROUP BY action ORDER BY n DESC, action`, utc(from), utc(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActionStat
	for rows.Next() {
		var a ActionStat
		if err := rows.Scan(&a.Name, &a.N, &a.Avg, &a.ScreenAvg); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UsageScreenOpens rend le nombre d'ouvertures de chaque écran entre deux dates (from compris, to exclu), le plus
// ouvert d'abord.
func (s *Store) UsageScreenOpens(from, to time.Time) ([]UsageCount, error) {
	return s.usageCounts(`SELECT screen, COUNT(*) AS n FROM usage_actions WHERE action = 'ouvrir_ecran' AND at >= ? AND at < ?
		GROUP BY screen ORDER BY n DESC, screen`, from, to)
}

// HasUsage dit si au moins une action d'usage est enregistrée.
func (s *Store) HasUsage() bool { return s.has("usage_actions") }
