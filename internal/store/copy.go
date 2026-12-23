package store

import (
	"database/sql"
	"fmt"
	"os"
)

// CopiedSecret remplace, dans une copie de la base, un texte où l'utilisateur a pu saisir un secret.
const CopiedSecret = "Texte retiré de la copie."

// CopyTo writes to path, which must not exist, an image of the database without the places where a secret is typed
// (subscription tokens, launch sheets and answers to questions) and with the tokens masked in the measured commands.
// The source database is not modified.
func (s *Store) CopyTo(path string) (err error) {
	if _, err := s.db.Exec(`VACUUM INTO ?`, path); err != nil {
		return fmt.Errorf("copie de la base : %w", err)
	}
	// Une copie dont les secrets n'ont pas tous été effacés ne reste pas.
	defer func() {
		if err != nil {
			os.Remove(path)
		}
	}()
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("droits de la copie : %w", err)
	}
	// Sans WAL ni journal sur disque : aucun fichier annexe ne garde les anciennes valeurs.
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(MEMORY)&_pragma=secure_delete(ON)")
	if err != nil {
		return fmt.Errorf("ouverture de la copie : %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	// Before the tokens are erased: once gone, nothing could recognise them in the commands.
	if err := maskCommands(db); err != nil {
		return fmt.Errorf("masquage des commandes de la copie : %w", err)
	}
	for _, q := range []struct {
		query string
		args  []any
	}{
		{`UPDATE subscriptions SET token = ''`, nil},
		{`UPDATE projects SET launch_sheet = ? WHERE launch_sheet != ''`, []any{CopiedSecret}},
		{`UPDATE questions SET answer = ? WHERE answer != ''`, []any{CopiedSecret}},
		{`VACUUM`, nil}, // retire les pages libres, où traîneraient d'anciennes valeurs
	} {
		if _, err := db.Exec(q.query, q.args...); err != nil {
			return fmt.Errorf("effacement des secrets de la copie : %w", err)
		}
	}
	return db.Close()
}

// maskCommands replaces each subscription token found in a measured command, longest first.
func maskCommands(db *sql.DB) error {
	rows, err := db.Query(`SELECT token FROM subscriptions WHERE token != '' ORDER BY length(token) DESC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var tokens []string
	for rows.Next() {
		var token string
		if err := rows.Scan(&token); err != nil {
			return err
		}
		tokens = append(tokens, token)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close() // the copy has a single connection
	for _, t := range tokens {
		if _, err := db.Exec(`UPDATE command_measures SET command = replace(command, ?, ?) WHERE instr(command, ?) > 0`, t, Masque, t); err != nil {
			return err
		}
	}
	return nil
}
