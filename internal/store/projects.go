package store

// Project est un dépôt géré par Newton.
type Project struct {
	ID                             int64
	Name, RemoteURL, DefaultBranch string
	Autonomous                     bool  // mode autonome par défaut des tickets du projet
	LastServedAt                   int64 // nanosecondes Unix du dernier lancement d'agent, pour servir les projets à tour de rôle
}

const projectCols = `id, name, remote_url, default_branch, autonomous, last_served_at`

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.Name, &p.RemoteURL, &p.DefaultBranch, &p.Autonomous, &p.LastServedAt)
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
