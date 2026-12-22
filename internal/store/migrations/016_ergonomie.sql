-- Quatrième passe de l'Auditeur, « ergonomie » : la liste fermée des passes est dans la table, qui est reconstruite.
CREATE TABLE audits_new (
	id INTEGER PRIMARY KEY,
	project_id INTEGER NOT NULL REFERENCES projects(id),
	auto INTEGER NOT NULL DEFAULT 0,
	state TEXT NOT NULL DEFAULT 'idle' CHECK (state IN ('idle','running','failed','done','abandoned')),
	pass TEXT NOT NULL DEFAULT 'fiabilite' CHECK (pass IN ('fiabilite','usage','tokens','ergonomie')),
	tries INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	created INTEGER NOT NULL DEFAULT 0,
	discarded INTEGER NOT NULL DEFAULT 0,
	started_at INTEGER NOT NULL, -- nanosecondes Unix
	ended_at INTEGER NOT NULL DEFAULT 0 -- nanosecondes Unix, 0 tant que l'audit n'est ni fini ni arrêté
);
INSERT INTO audits_new (id, project_id, auto, state, pass, tries, error, created, discarded, started_at, ended_at)
	SELECT id, project_id, auto, state, pass, tries, error, created, discarded, started_at, ended_at FROM audits;
DROP TABLE audits;
ALTER TABLE audits_new RENAME TO audits;

-- Nom du fichier de la capture jointe à une proposition, '' sans capture. Cette colonne fait foi : un fichier laissé
-- sur le disque par un arrêt brutal n'est jamais affiché.
ALTER TABLE proposals ADD COLUMN capture TEXT NOT NULL DEFAULT '';
