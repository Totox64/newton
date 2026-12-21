package store

import (
	"database/sql"
	_ "embed"
	"fmt"
)

//go:embed migrations/002_workflow.sql
var migration002 string

//go:embed migrations/003_integration.sql
var migration003 string

//go:embed migrations/004_cleanup.sql
var migration004 string

// migrations liste les changements de schéma dans l'ordre. La version de la base
// (PRAGMA user_version) est le nombre de migrations déjà appliquées.
// La première est le schéma du plan 1/4 : ses IF NOT EXISTS la rendent sans effet
// sur une base créée avant l'arrivée des versions.
var migrations = []string{schema, migration002, migration003, migration004}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("base en version %d, plus récente que ce Newton (version %d)", version, len(migrations))
	}
	for i := version; i < len(migrations); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d : %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d : %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migration %d : %w", i+1, err)
		}
	}
	return nil
}
