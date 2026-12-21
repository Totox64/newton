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
