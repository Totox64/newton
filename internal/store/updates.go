package store

import (
	"database/sql"
	"errors"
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
