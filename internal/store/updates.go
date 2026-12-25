package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// AutoUpdate dit si la mise à jour automatique est activée ; coupée tant que rien n'est enregistré.
func (s *Store) AutoUpdate() (bool, error) {
	var on bool
	err := s.db.QueryRow(`SELECT enabled FROM auto_update WHERE id = 1`).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return on, err
}

// SetAutoUpdate active ou coupe la mise à jour automatique.
func (s *Store) SetAutoUpdate(on bool) error {
	_, err := s.db.Exec(`INSERT INTO auto_update (id, enabled) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET enabled = excluded.enabled`, on)
	return err
}

// Étapes en échec d'une mise à jour (liste fermée, reprise par une contrainte de la table).
const (
	StageConstruction = "construction"
	StageSauvegarde   = "sauvegarde"
	StageDemarrage    = "demarrage"
	StageControle     = "controle"
	StageInterruption = "interruption" // le lanceur ou la machine s'est arrêté au milieu
)

// Libellés des étapes : le nom seul, et la tournure « échec … ».
var stageLabels = map[string]struct{ Name, Failed string }{
	StageConstruction: {"construction", "à la construction"},
	StageSauvegarde:   {"sauvegarde de la base", "à la sauvegarde"},
	StageDemarrage:    {"démarrage", "au démarrage"},
	StageControle:     {"contrôle de bon fonctionnement", "au contrôle"},
	StageInterruption: {"mise à jour interrompue", "par interruption"},
}

// StageName rend le nom d'une étape en échec.
func StageName(stage string) string { return stageLabels[stage].Name }

// UpdateErrorMax est la longueur gardée d'une erreur de mise à jour : la fin de la sortie, où est la cause.
const UpdateErrorMax = 4000

// UpdateOutputKept est la fin de sortie à garder avant RecordUpdate, qui masque puis coupe à UpdateErrorMax. Bien
// plus longue : un token entamé par la première coupure disparaît à la seconde, même après le raccourcissement
// dû au masquage.
const UpdateOutputKept = 64 * UpdateErrorMax

// Update est le résultat d'une tentative de mise à jour.
type Update struct {
	Attempt    string    `json:"tentative"` // identifiant de la tentative : un résultat n'est enregistré qu'une fois
	Commit     string    `json:"commit"`    // version visée
	From       string    `json:"depuis"`    // version en service au départ
	OK         bool      `json:"reussie"`
	Stage      string    `json:"etape,omitempty"`
	Error      string    `json:"erreur,omitempty"`
	RolledBack bool      `json:"retour_arriere,omitempty"`
	Started    time.Time `json:"debut"`
	At         time.Time `json:"fin"`
	TicketID   int64     `json:"-"` // ticket de bug, 0 sans projet Newton
}

// ShortSHA abrège un commit pour l'affichage.
func ShortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// RecordUpdate écrit en une seule transaction le résultat d'une tentative : sa ligne, ses événements du journal et,
// pour le premier échec d'une version, le ticket de bug au Backlog du projet Newton. Une tentative déjà
// enregistrée n'est pas réécrite. Les tokens d'abonnement sont masqués.
func (s *Store) RecordUpdate(u Update) error {
	if u.Started.IsZero() {
		u.Started = u.At
	}
	return s.inTx(func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM updates WHERE attempt = ?`, u.Attempt).Scan(&n); err != nil || n > 0 {
			return err
		}
		tokens, err := queryStrings(tx, `SELECT token FROM subscriptions`)
		if err != nil {
			return err
		}
		// Masqué avant d'être coupé : une coupure au milieu d'un token le laisserait passer.
		u.Error = tail(MaskTokens(u.Error, tokens), UpdateErrorMax)
		var project int64
		err = tx.QueryRow(`SELECT project_id FROM newton_projects ORDER BY project_id LIMIT 1`).Scan(&project)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var ticket int64
		if !u.OK {
			err = tx.QueryRow(`SELECT ticket_id FROM updates WHERE commit_sha = ? AND ticket_id IS NOT NULL LIMIT 1`, u.Commit).Scan(&ticket)
			if errors.Is(err, sql.ErrNoRows) {
				ticket, err = 0, nil
				if project != 0 {
					ticket, err = insertUpdateBug(tx, project, u)
				}
			}
			if err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO updates (attempt, commit_sha, from_sha, stage, error, ok, rolled_back, at, ticket_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, u.Attempt, u.Commit, u.From, u.Stage, u.Error, u.OK, u.RolledBack,
			u.At.UTC().Format(time.RFC3339), nullID(ticket)); err != nil {
			return err
		}
		event := func(at time.Time, kind, message string) error {
			_, err := tx.Exec(`INSERT INTO events (at, kind, message, project_id, ticket_id) VALUES (?, ?, ?, ?, ?)`,
				at.UTC().Format(time.RFC3339), kind, message, nullID(project), nullID(ticket))
			return err
		}
		to := "Mise à jour vers " + ShortSHA(u.Commit)
		if err := event(u.Started, EventMajDebut, to+" : début"); err != nil {
			return err
		}
		if u.OK {
			return event(u.At, EventMajReussie, to+" : réussie")
		}
		if err := event(u.At, EventMajEchec, to+" : échec "+stageLabels[u.Stage].Failed); err != nil || !u.RolledBack {
			return err
		}
		return event(u.At, EventRetourArriere, fmt.Sprintf("Retour arrière vers %s : %s en échec %s",
			ShortSHA(u.From), ShortSHA(u.Commit), stageLabels[u.Stage].Failed))
	})
}

func insertUpdateBug(tx *sql.Tx, project int64, u Update) (int64, error) {
	rollback := "aucun, la version en service n'a pas été arrêtée"
	if u.RolledBack {
		rollback = "vers `" + ShortSHA(u.From) + "`"
	}
	// Bloc de code par retrait : aucune sortie de construction ne peut le refermer.
	description := fmt.Sprintf("**Commit en cause :** `%s`\n**Étape en échec :** %s\n**Retour arrière :** %s\n\n**Erreur :**\n\n    %s\n",
		u.Commit, stageLabels[u.Stage].Name, rollback, strings.ReplaceAll(u.Error, "\n", "\n    "))
	res, err := tx.Exec(`INSERT INTO tickets (project_id, kind, title, description, created_at, position)
		VALUES (?, 'bug', ?, ?, ?, (SELECT COALESCE(MAX(position), 0) + 1 FROM tickets WHERE project_id = ?))`,
		project, "Mise à jour vers "+ShortSHA(u.Commit)+" : échec "+stageLabels[u.Stage].Failed, description, now(), project)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// LastUpdate rend la dernière tentative terminée.
func (s *Store) LastUpdate() (Update, bool, error) {
	var u Update
	var at string
	err := s.db.QueryRow(`SELECT attempt, commit_sha, from_sha, stage, error, ok, rolled_back, at, COALESCE(ticket_id, 0)
		FROM updates ORDER BY id DESC LIMIT 1`).Scan(&u.Attempt, &u.Commit, &u.From, &u.Stage, &u.Error, &u.OK, &u.RolledBack, &at, &u.TicketID)
	if errors.Is(err, sql.ErrNoRows) {
		return Update{}, false, nil
	}
	u.At, _ = time.Parse(time.RFC3339, at)
	return u, err == nil, err
}

// MarkAutoAttempt notes that this update attempt was decided by Newton, not asked for by the button.
func (s *Store) MarkAutoAttempt(attempt string) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO auto_update_attempts (attempt) VALUES (?)`, attempt)
	return err
}

// LastAutoUpdate returns when the last successful automatic update ended.
func (s *Store) LastAutoUpdate() (time.Time, bool, error) {
	var at string
	err := s.db.QueryRow(`SELECT at FROM updates WHERE ok = 1 AND attempt IN (SELECT attempt FROM auto_update_attempts)
		ORDER BY id DESC LIMIT 1`).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	t, err := time.Parse(time.RFC3339, at)
	return t, err == nil, err
}

// FailedUpdate dit si cette version a déjà échoué : elle n'est alors plus retentée seule.
func (s *Store) FailedUpdate(commit string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM updates WHERE commit_sha = ? AND ok = 0`, commit).Scan(&n)
	return n > 0, err
}

func queryStrings(tx *sql.Tx, query string) ([]string, error) {
	rows, err := tx.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// tail garde les n derniers octets d'un texte, sans caractère coupé.
func tail(text string, n int) string {
	if len(text) > n {
		text = text[len(text)-n:]
	}
	return strings.ToValidUTF8(text, "")
}
