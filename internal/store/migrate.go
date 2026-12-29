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

//go:embed migrations/005_execution.sql
var migration005 string

//go:embed migrations/006_expiry.sql
var migration006 string

//go:embed migrations/007_weights.sql
var migration007 string

//go:embed migrations/008_machine_share.sql
var migration008 string

//go:embed migrations/009_command_measures.sql
var migration009 string

//go:embed migrations/010_pr_title.sql
var migration010 string

//go:embed migrations/011_journal.sql
var migration011 string

//go:embed migrations/012_usage.sql
var migration012 string

//go:embed migrations/013_mesures.sql
var migration013 string

//go:embed migrations/014_propositions.sql
var migration014 string

//go:embed migrations/015_audits.sql
var migration015 string

//go:embed migrations/016_ergonomie.sql
var migration016 string

//go:embed migrations/017_mise_a_jour.sql
var migration017 string

//go:embed migrations/018_cout_session.sql
var migration018 string

//go:embed migrations/019_origine_poids.sql
var migration019 string

//go:embed migrations/020_dernier_projet.sql
var migration020 string

//go:embed migrations/021_date_fusion.sql
var migration021 string

//go:embed migrations/022_limite_agents.sql
var migration022 string

//go:embed migrations/023_audit_selection.sql
var migration023 string

//go:embed migrations/024_reordonner.sql
var migration024 string

//go:embed migrations/025_passes.sql
var migration025 string

//go:embed migrations/026_couts_partiels.sql
var migration026 string

//go:embed migrations/027_ticket_parent.sql
var migration027 string

//go:embed migrations/028_attente_inactive.sql
var migration028 string

//go:embed migrations/029_reprise_lancements.sql
var migration029 string

//go:embed migrations/030_prio.sql
var migration030 string

//go:embed migrations/031_commit_relu.sql
var migration031 string

//go:embed migrations/032_selection_seule.sql
var migration032 string

//go:embed migrations/033_relance_ci.sql
var migration033 string

//go:embed migrations/034_commit_recette.sql
var migration034 string

//go:embed migrations/035_etapes.sql
var migration035 string

//go:embed migrations/036_cause_lancement.sql
var migration036 string

//go:embed migrations/037_delai_suspension.sql
var migration037 string

//go:embed migrations/038_modifier_demande.sql
var migration038 string

//go:embed migrations/039_conflit_anticipe.sql
var migration039 string

//go:embed migrations/040_findings.sql
var migration040 string

//go:embed migrations/041_revue_pr.sql
var migration041 string

//go:embed migrations/042_defauts_ici.sql
var migration042 string

//go:embed migrations/043_ticket_closures.sql
var migration043 string

// migrations liste les changements de schéma dans l'ordre. La version de la base
// (PRAGMA user_version) est le nombre de migrations déjà appliquées.
// La première est le schéma du plan 1/4 : ses IF NOT EXISTS la rendent sans effet
// sur une base créée avant l'arrivée des versions.
var migrations = []string{schema, migration002, migration003, migration004, migration005, migration006, migration007, migration008, migration009, migration010, migration011, migration012, migration013, migration014, migration015, migration016, migration017, migration018, migration019, migration020, migration021, migration022, migration023, migration024, migration025, migration026, migration027, migration028, migration029, migration030, migration031, migration032, migration033, migration034, migration035, migration036, migration037, migration038, migration039, migration040, migration041, migration042, migration043}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return fmt.Errorf("base en version %d, plus récente que ce Newton (version %d)", version, len(migrations))
	}
	// Une migration peut reconstruire une table : les clés étrangères sont suspendues le temps de la migration
	// (la consigne n'a d'effet qu'hors transaction), puis vérifiées avant de valider.
	if version < len(migrations) {
		if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
			return err
		}
		defer db.Exec(`PRAGMA foreign_keys = ON`)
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
		if err := foreignKeyCheck(tx); err != nil {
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

// foreignKeyCheck refuse une migration qui laisserait une référence vers une ligne absente.
func foreignKeyCheck(tx *sql.Tx) error {
	rows, err := tx.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var table string
		var rowid sql.NullInt64
		var parent string
		var fkid int
		rows.Scan(&table, &rowid, &parent, &fkid)
		return fmt.Errorf("référence cassée dans %s vers %s", table, parent)
	}
	return rows.Err()
}
