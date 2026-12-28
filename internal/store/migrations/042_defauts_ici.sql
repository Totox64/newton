-- A reported defect may name the ticket already about it, and the user may have it fixed in its own ticket: here is
-- that choice, sent_run_id the Developer run which was given the defect.
ALTER TABLE findings ADD COLUMN existing_id INTEGER REFERENCES tickets(id);
ALTER TABLE findings ADD COLUMN here INTEGER NOT NULL DEFAULT 0 CHECK (here IN (0, 1));
ALTER TABLE findings ADD COLUMN sent_run_id INTEGER REFERENCES runs(id);

-- Fixing a defect here and removing the link to an existing ticket join the closed list of usage actions: the table is
-- rebuilt.
CREATE TABLE usage_actions_new (
	id INTEGER PRIMARY KEY,
	at TEXT NOT NULL,
	screen TEXT NOT NULL CHECK (screen IN ('a_traiter','projets','kanban','fiche','journal','reglages','mesures')),
	part TEXT CHECK (part IS NULL OR part IN ('spec','design','architecture','developpement','revue','recette')),
	action TEXT NOT NULL CHECK (action IN ('ouvrir_ecran','ouvrir_piece','ouvrir_pr','creer_projet','creer_ticket','repondre','valider','demander_modification','renvoyer','relancer','autoriser_ci','mettre_en_pause','reprendre','regler_autonome_ticket','passer_premier','annuler','regler_autonome_projet','regler_fusion','refaire_fiche_lancement','regler_poids','regler_part_machine','ajouter_abonnement','tester_abonnement','remplacer_token','valider_proposition','rejeter_proposition','lancer_audit','relancer_audit','abandonner_audit','regler_maj_auto','lancer_maj','regler_limite_agents','reordonner','reprendre_lancements','regler_prio_ticket','lancer_selection','modifier_demande','ecarter_defaut','traiter_defaut_ici','retirer_rapprochement')),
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
