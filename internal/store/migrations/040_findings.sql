-- Defects an agent reports outside the scope of its ticket. They stay when their part is rewritten.
CREATE TABLE findings (
	id INTEGER PRIMARY KEY,
	ticket_id INTEGER NOT NULL REFERENCES tickets(id),
	part TEXT NOT NULL CHECK (part IN ('spec','design','architecture','developpement','revue','recette')),
	pass INTEGER NOT NULL,
	title TEXT NOT NULL CHECK (title != ''),
	description TEXT NOT NULL CHECK (description != ''),
	dismissed INTEGER NOT NULL DEFAULT 0 CHECK (dismissed IN (0, 1)),
	created_at TEXT NOT NULL
);
CREATE INDEX findings_ticket ON findings (ticket_id);
-- The tickets created from a defect: a new one may follow a cancelled one, the latest counts.
CREATE TABLE finding_tickets (
	ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
	finding_id INTEGER NOT NULL REFERENCES findings(id)
);
CREATE INDEX finding_tickets_finding ON finding_tickets (finding_id);

-- Dismissing or restoring a defect joins the closed list of usage actions: the table is rebuilt.
CREATE TABLE usage_actions_new (
	id INTEGER PRIMARY KEY,
	at TEXT NOT NULL,
	screen TEXT NOT NULL CHECK (screen IN ('a_traiter','projets','kanban','fiche','journal','reglages','mesures')),
	part TEXT CHECK (part IS NULL OR part IN ('spec','design','architecture','developpement','revue','recette')),
	action TEXT NOT NULL CHECK (action IN ('ouvrir_ecran','ouvrir_piece','ouvrir_pr','creer_projet','creer_ticket','repondre','valider','demander_modification','renvoyer','relancer','autoriser_ci','mettre_en_pause','reprendre','regler_autonome_ticket','passer_premier','annuler','regler_autonome_projet','regler_fusion','refaire_fiche_lancement','regler_poids','regler_part_machine','ajouter_abonnement','tester_abonnement','remplacer_token','valider_proposition','rejeter_proposition','lancer_audit','relancer_audit','abandonner_audit','regler_maj_auto','lancer_maj','regler_limite_agents','reordonner','reprendre_lancements','regler_prio_ticket','lancer_selection','modifier_demande','ecarter_defaut')),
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
