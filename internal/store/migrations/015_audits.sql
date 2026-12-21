-- Audits de l'Auditeur. Des tables à part, comme les propositions : projects et runs gardent leur forme.
CREATE TABLE audits (
	id INTEGER PRIMARY KEY,
	project_id INTEGER NOT NULL REFERENCES projects(id),
	auto INTEGER NOT NULL DEFAULT 0,
	state TEXT NOT NULL DEFAULT 'idle' CHECK (state IN ('idle','running','failed','done','abandoned')),
	pass TEXT NOT NULL DEFAULT 'fiabilite' CHECK (pass IN ('fiabilite','usage','tokens')),
	tries INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	created INTEGER NOT NULL DEFAULT 0,
	discarded INTEGER NOT NULL DEFAULT 0,
	started_at INTEGER NOT NULL, -- nanosecondes Unix
	ended_at INTEGER NOT NULL DEFAULT 0 -- nanosecondes Unix, 0 tant que l'audit n'est ni fini ni arrêté
);
CREATE TABLE audit_runs (
	run_id INTEGER PRIMARY KEY REFERENCES runs(id),
	audit_id INTEGER NOT NULL REFERENCES audits(id),
	pass TEXT NOT NULL
);

-- Les trois actions d'audit entrent dans la liste fermée des actions d'usage : la table est reconstruite.
CREATE TABLE usage_actions_new (
	id INTEGER PRIMARY KEY,
	at TEXT NOT NULL,
	screen TEXT NOT NULL CHECK (screen IN ('a_traiter','projets','kanban','fiche','journal','reglages','mesures')),
	part TEXT CHECK (part IS NULL OR part IN ('spec','design','architecture','developpement','revue','recette')),
	action TEXT NOT NULL CHECK (action IN ('ouvrir_ecran','ouvrir_piece','ouvrir_pr','creer_projet','creer_ticket','repondre','valider','demander_modification','renvoyer','relancer','autoriser_ci','mettre_en_pause','reprendre','regler_autonome_ticket','passer_premier','annuler','regler_autonome_projet','regler_fusion','refaire_fiche_lancement','regler_poids','regler_part_machine','ajouter_abonnement','tester_abonnement','remplacer_token','valider_proposition','rejeter_proposition','lancer_audit','relancer_audit','abandonner_audit')),
	result TEXT NOT NULL CHECK (result IN ('acceptee','refusee')),
	project_id INTEGER REFERENCES projects(id),
	ticket_id INTEGER REFERENCES tickets(id),
	journey TEXT,
	rank INTEGER,
	clicks INTEGER
);
INSERT INTO usage_actions_new (id, at, screen, part, action, result, project_id, ticket_id, journey, rank, clicks)
	SELECT id, at, screen, part, action, result, project_id, ticket_id, journey, rank, clicks FROM usage_actions;
DROP TABLE usage_actions;
ALTER TABLE usage_actions_new RENAME TO usage_actions;
CREATE INDEX usage_actions_at ON usage_actions (at);
