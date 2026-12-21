package store

import "fmt"

// DefaultWeight est le poids d'un couple projet/abonnement dont rien n'a été réglé.
const DefaultWeight = 3

// Weights donne le poids de chaque abonnement pour un projet (DefaultWeight si rien n'est réglé).
func (s *Store) Weights(projectID int64) (map[int64]int, error) {
	rows, err := s.db.Query(`SELECT s.id, COALESCE(ps.weight, ?) FROM subscriptions s
		LEFT JOIN project_subscriptions ps ON ps.subscription_id = s.id AND ps.project_id = ?`, DefaultWeight, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var w int
		if err := rows.Scan(&id, &w); err != nil {
			return nil, err
		}
		out[id] = w
	}
	return out, rows.Err()
}

// AllWeights donne les poids de tous les projets : projet puis abonnement.
func (s *Store) AllWeights() (map[int64]map[int64]int, error) {
	rows, err := s.db.Query(`SELECT p.id, s.id, COALESCE(ps.weight, ?) FROM projects p CROSS JOIN subscriptions s
		LEFT JOIN project_subscriptions ps ON ps.subscription_id = s.id AND ps.project_id = p.id`, DefaultWeight)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]map[int64]int{}
	for rows.Next() {
		var p, id int64
		var w int
		if err := rows.Scan(&p, &id, &w); err != nil {
			return nil, err
		}
		if out[p] == nil {
			out[p] = map[int64]int{}
		}
		out[p][id] = w
	}
	return out, rows.Err()
}

// SetWeights écrit les poids d'un projet en une seule transaction : tout ou rien.
func (s *Store) SetWeights(projectID int64, weights map[int64]int) error {
	for id, w := range weights {
		if w < 0 || w > 5 {
			return fmt.Errorf("poids %d hors de 0 à 5 (abonnement %d)", w, id)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM projects WHERE id = ?`, projectID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	for id, w := range weights {
		if err := tx.QueryRow(`SELECT COUNT(*) FROM subscriptions WHERE id = ?`, id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(`INSERT INTO project_subscriptions (project_id, subscription_id, weight) VALUES (?, ?, ?)
			ON CONFLICT(project_id, subscription_id) DO UPDATE SET weight = excluded.weight`, projectID, id, w); err != nil {
			return mapErr(err)
		}
	}
	return tx.Commit()
}
