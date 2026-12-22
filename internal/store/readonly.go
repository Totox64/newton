package store

import (
	"database/sql"
	"fmt"
	"os"
)

// OpenReadOnly ouvre une base existante sans rien pouvoir y écrire : ni création, ni droits changés, ni
// migration. Elle sert à en lire une copie (CopyTo) : les autres lectures attendent un schéma à jour.
func OpenReadOnly(path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("ouverture de la base : %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("ouverture de la base : %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ouverture de la base : %w", err)
	}
	return &Store{db: db}, nil
}
