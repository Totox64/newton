package store

import (
	"fmt"
	"time"
)

// Project est un dépôt géré par Newton.
type Project struct {
	ID                             int64
	Name, RemoteURL, DefaultBranch string
	Autonomous                     bool   // mode autonome par défaut des tickets du projet
	LastServedAt                   int64  // nanosecondes Unix du dernier lancement d'agent, pour servir les projets à tour de rôle
	MergeMethod                    string // "squash", "merge" ou "rebase"
	NoCI                           bool   // la dernière PR fusionnée n'avait aucun contrôle de CI

	LaunchSheet     string    // fiche de lancement : comment démarrer et tester le projet, en Markdown
	LaunchState     string    // "" à écrire, "running", "done" ou "failed"
	LaunchError     string    // dernière erreur de l'Éclaireur
	LaunchUpdatedAt time.Time // dernière écriture de la fiche

	IsNewton bool // le dépôt du projet est celui de Newton : son Kanban montre les propositions
}

const projectCols = `id, name, remote_url, default_branch, autonomous, last_served_at, merge_method, no_ci,
	launch_sheet, launch_state, launch_error, launch_updated_at,
	EXISTS (SELECT 1 FROM newton_projects WHERE project_id = projects.id)`

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	var updated string
	err := row.Scan(&p.ID, &p.Name, &p.RemoteURL, &p.DefaultBranch, &p.Autonomous, &p.LastServedAt, &p.MergeMethod, &p.NoCI,
		&p.LaunchSheet, &p.LaunchState, &p.LaunchError, &updated, &p.IsNewton)
	p.LaunchUpdatedAt, _ = time.Parse(time.RFC3339, updated)
	return p, mapErr(err)
}

// CreateProject enregistre un projet.
func (s *Store) CreateProject(name, remoteURL, defaultBranch string) (Project, error) {
	res, err := s.db.Exec(`INSERT INTO projects (name, remote_url, default_branch, created_at) VALUES (?, ?, ?, ?)`,
		name, remoteURL, defaultBranch, now())
	if err != nil {
		return Project{}, mapErr(err)
	}
	id, _ := res.LastInsertId()
	return s.Project(id)
}

// Projects liste les projets par nom.
func (s *Store) Projects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT ` + projectCols + ` FROM projects ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Project renvoie un projet.
func (s *Store) Project(id int64) (Project, error) {
	return scanProject(s.db.QueryRow(`SELECT `+projectCols+` FROM projects WHERE id = ?`, id))
}

// SetProjectAutonomous règle le mode autonome par défaut du projet.
func (s *Store) SetProjectAutonomous(id int64, on bool) error {
	_, err := s.db.Exec(`UPDATE projects SET autonomous = ? WHERE id = ?`, on, id)
	return err
}

// TouchProject note l'instant du dernier lancement d'agent pour ce projet.
func (s *Store) TouchProject(id, unix int64) error {
	_, err := s.db.Exec(`UPDATE projects SET last_served_at = ? WHERE id = ?`, unix, id)
	return err
}

// SetNewton note si le projet est celui de Newton.
func (s *Store) SetNewton(id int64, on bool) error {
	query := `DELETE FROM newton_projects WHERE project_id = ?`
	if on {
		query = `INSERT OR IGNORE INTO newton_projects (project_id) VALUES (?)`
	}
	_, err := s.db.Exec(query, id)
	return err
}

// MergeMethods sont les méthodes de fusion acceptées.
var MergeMethods = []string{"squash", "merge", "rebase"}

// SetMergeMethod règle la méthode de fusion des PR du projet : "squash", "merge" ou "rebase".
func (s *Store) SetMergeMethod(id int64, method string) error {
	switch method {
	case "squash", "merge", "rebase":
	default:
		return fmt.Errorf("méthode de fusion %q inconnue : squash, merge ou rebase", method)
	}
	_, err := s.db.Exec(`UPDATE projects SET merge_method = ? WHERE id = ?`, method, id)
	return err
}

// SetNoCI note si le projet fusionne ses tickets sans contrôle de CI.
func (s *Store) SetNoCI(id int64, on bool) error {
	_, err := s.db.Exec(`UPDATE projects SET no_ci = ? WHERE id = ?`, on, id)
	return err
}

// ClaimLaunch réserve l'écriture de la fiche de lancement d'un projet qui n'en a pas, ou dont l'écriture a échoué.
// Une seule requête : deux appels simultanés ne peuvent pas réussir tous les deux.
func (s *Store) ClaimLaunch(id int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE projects SET launch_state = 'running' WHERE id = ? AND launch_state IN ('', 'failed')`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// SetLaunch enregistre l'état de la fiche de lancement, son contenu et la dernière erreur.
func (s *Store) SetLaunch(id int64, state, sheet, errMsg string) error {
	_, err := s.db.Exec(`UPDATE projects SET launch_state = ?, launch_error = ?,
		launch_updated_at = CASE WHEN launch_sheet = ? THEN launch_updated_at ELSE ? END, launch_sheet = ? WHERE id = ?`,
		state, errMsg, sheet, now(), sheet, id)
	return err
}

// CorrectLaunch enregistre une fiche corrigée par le Testeur. L'état passe à « done », sauf s'il vaut
// « running » : un Éclaireur écrit alors la fiche, et un second ne doit pas pouvoir partir.
func (s *Store) CorrectLaunch(id int64, sheet string) error {
	_, err := s.db.Exec(`UPDATE projects SET
		launch_state = CASE WHEN launch_state = 'running' THEN 'running' ELSE 'done' END,
		launch_error = CASE WHEN launch_state = 'running' THEN launch_error ELSE '' END,
		launch_updated_at = CASE WHEN launch_sheet = ? THEN launch_updated_at ELSE ? END, launch_sheet = ? WHERE id = ?`,
		sheet, now(), sheet, id)
	return err
}

// ResetLaunch demande une nouvelle écriture de la fiche de lancement.
func (s *Store) ResetLaunch(id int64) error {
	_, err := s.db.Exec(`UPDATE projects SET launch_state = '' WHERE id = ? AND launch_state != 'running'`, id)
	return err
}
