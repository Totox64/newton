package store

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// Counts sont les nombres relevés à la sauvegarde, que le contrôle d'une nouvelle version doit retrouver.
type Counts struct {
	Projects int `json:"projets"`
	Tickets  int `json:"tickets"`
}

// Health est ce qu'une instance dit de sa base au contrôle d'une mise à jour. Le lanceur d'une version ancienne
// lit la réponse d'une version future : les noms des champs JSON ne changent plus.
type Health struct {
	Schema   int  `json:"schema"`
	Expected int  `json:"schema_attendu"`
	Sound    bool `json:"integrite"`
	Counts
}

const countQuery = `SELECT (SELECT COUNT(*) FROM projects), (SELECT COUNT(*) FROM tickets)`

// Health lit l'état de la base.
func (s *Store) Health() (Health, error) {
	h := Health{Expected: len(migrations)}
	var check string
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&h.Schema); err != nil {
		return h, err
	}
	if err := s.db.QueryRow(`PRAGMA quick_check(1)`).Scan(&check); err != nil {
		return h, err
	}
	h.Sound = check == "ok"
	err := s.db.QueryRow(countQuery).Scan(&h.Projects, &h.Tickets)
	return h, err
}

// Backup écrit dans dest une image complète de la base path, secrets compris, lisible par l'utilisateur seul,
// et rend les nombres qu'elle contient. La base n'est pas migrée : le lanceur peut être plus ancien qu'elle.
func Backup(path, dest string) (c Counts, err error) {
	// VACUUM INTO accepte un fichier vide : le créer d'abord fixe ses droits avant qu'il reçoive les tokens.
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return c, fmt.Errorf("sauvegarde de la base : %w", err)
	}
	f.Close()
	defer func() {
		if err != nil {
			os.Remove(dest)
		}
	}()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return c, fmt.Errorf("sauvegarde de la base : %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`VACUUM INTO ?`, dest); err != nil {
		return c, fmt.Errorf("sauvegarde de la base : %w", err)
	}
	if err := db.QueryRow(countQuery).Scan(&c.Projects, &c.Tickets); err != nil {
		return c, fmt.Errorf("lecture de la base sauvegardée : %w", err)
	}
	return c, syncFile(dest)
}

// Restore remet la sauvegarde à la place de la base path. Aucun processus ne doit avoir la base ouverte.
func Restore(backup, path string) error {
	in, err := os.Open(backup)
	if err != nil {
		return fmt.Errorf("restauration de la base : %w", err)
	}
	defer in.Close()
	tmp := path + ".restauration"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("restauration de la base : %w", err)
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Sync(), out.Close()); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("restauration de la base : %w", err)
	}
	// Les fichiers annexes appartiennent à la base remplacée : rejoués sur la sauvegarde, ils la corrompraient.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("restauration de la base : %w", err)
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("restauration de la base : %w", err)
	}
	return nil
}

func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
