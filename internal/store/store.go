// Package store garde l'état de Newton dans une base SQLite.
package store

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

var (
	// ErrDuplicate signale un nom déjà pris.
	ErrDuplicate = errors.New("ce nom existe déjà")
	// ErrNotFound signale une ligne absente.
	ErrNotFound = errors.New("introuvable")
	// ErrBadParent signale un ticket parent inacceptable : introuvable, d'un autre projet, terminé, annulé ou proposition.
	ErrBadParent = errors.New("ticket parent non disponible")
	// ErrNotEditable reports a ticket whose request can no longer be changed (see Ticket.Editable).
	ErrNotEditable = errors.New("la demande du ticket ne peut plus être modifiée")
)

//go:embed schema.sql
var schema string

// Store donne accès à la base.
type Store struct {
	db *sql.DB
	// usageMu et usageChanges : les écritures des données d'usage ne comptent pas dans Changes (voir usage.go).
	usageMu      sync.Mutex
	usageChanges int64
}

// Open ouvre la base, la crée au besoin (lisible par l'utilisateur seul) et applique les migrations manquantes.
func Open(path string) (*Store, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("ouverture de la base : %w", err)
	}
	f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("droits de la base : %w", err)
	}
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("ouverture de la base : %w", err)
	}
	// Une seule connexion : SQLite n'accepte qu'un écrivain, et cela évite les verrous entre goroutines.
	db.SetMaxOpenConns(1)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("schéma de la base : %w", err)
	}
	return &Store{db: db}, nil
}

// Close ferme la base.
func (s *Store) Close() error { return s.db.Close() }

// Changes renvoie le nombre de lignes modifiées depuis l'ouverture de la base.
// Il augmente à chaque écriture : les pages s'en servent pour savoir qu'il y a du nouveau.
// Les écritures des données d'usage n'y comptent pas : chaque page ouverte en ajoute une, et toutes les pages
// ouvertes se rechargeraient à chaque fois.
func (s *Store) Changes() (int64, error) {
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	var n int64
	err := s.db.QueryRow(`SELECT total_changes()`).Scan(&n)
	return n - s.usageChanges, err
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// mapErr traduit les erreurs SQLite en erreurs du paquet.
func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case strings.Contains(err.Error(), "UNIQUE constraint failed"):
		return ErrDuplicate
	}
	return err
}
