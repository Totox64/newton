package store

// Project est un dépôt géré par Newton.
type Project struct {
	ID                             int64
	Name, RemoteURL, DefaultBranch string
}

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.Name, &p.RemoteURL, &p.DefaultBranch)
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
	rows, err := s.db.Query(`SELECT id, name, remote_url, default_branch FROM projects ORDER BY name`)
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
	return scanProject(s.db.QueryRow(`SELECT id, name, remote_url, default_branch FROM projects WHERE id = ?`, id))
}
