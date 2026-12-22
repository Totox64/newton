package store

import (
	"database/sql"
	"errors"
)

// Part de machine par défaut, en pourcentage du CPU et de la RAM.
const (
	DefaultCPUShare = 50
	DefaultMemShare = 50
)

// MachineShare renvoie la part de CPU et de RAM réglée, en pourcentage ; 50 et 50 si rien n'est enregistré.
func (s *Store) MachineShare() (cpu, mem int, err error) {
	err = s.db.QueryRow(`SELECT cpu, mem FROM machine_share WHERE id = 1`).Scan(&cpu, &mem)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultCPUShare, DefaultMemShare, nil
	}
	return cpu, mem, err
}

// SetMachineShare enregistre la part de CPU et de RAM, en pourcentage.
func (s *Store) SetMachineShare(cpu, mem int) error {
	_, err := s.db.Exec(`INSERT INTO machine_share (id, cpu, mem) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET cpu = excluded.cpu, mem = excluded.mem`, cpu, mem)
	return err
}

// SetLastProject note le dernier projet consulté. Rien n'est écrit si c'est déjà lui, ou si le projet n'existe pas :
// Changes ne bouge alors pas, et les pages ouvertes ne se rafraîchissent pas.
func (s *Store) SetLastProject(id int64) error {
	_, err := s.db.Exec(`INSERT INTO last_project (id, project_id) SELECT 1, id FROM projects WHERE id = ?
		ON CONFLICT(id) DO UPDATE SET project_id = excluded.project_id WHERE project_id <> excluded.project_id`, id)
	return err
}

// LastProject renvoie le dernier projet consulté ; sans consultation, le seul projet existant, sinon rien.
func (s *Store) LastProject() (Project, bool, error) {
	p, err := scanProject(s.db.QueryRow(`SELECT ` + projectCols + ` FROM projects
		WHERE id = (SELECT project_id FROM last_project WHERE id = 1)`))
	if !errors.Is(err, ErrNotFound) {
		return p, err == nil, err
	}
	all, err := s.Projects()
	if err != nil || len(all) != 1 {
		return Project{}, false, err
	}
	return all[0], true, nil
}
