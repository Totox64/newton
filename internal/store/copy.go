package store

import (
	"database/sql"
	"fmt"
	"os"
)

// CopiedSecret remplace, dans une copie de la base, un texte où l'utilisateur a pu saisir un secret.
const CopiedSecret = "Texte retiré de la copie."

// CopyTo écrit dans path, qui ne doit pas exister, une image de la base sans les endroits où un secret est saisi :
// tokens des abonnements, fiches de lancement et réponses aux questions. La base source n'est pas modifiée.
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
