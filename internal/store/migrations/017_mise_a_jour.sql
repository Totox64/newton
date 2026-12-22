-- Mise à jour de Newton par lui-même : une ligne par tentative terminée, et l'interrupteur, coupé par défaut.
CREATE TABLE updates (
	id INTEGER PRIMARY KEY,
	attempt TEXT NOT NULL UNIQUE,
	commit_sha TEXT NOT NULL,
	from_sha TEXT NOT NULL,
	stage TEXT NOT NULL DEFAULT '' CHECK (stage IN ('','construction','sauvegarde','demarrage','controle','interruption')),
	error TEXT NOT NULL DEFAULT '',
	ok INTEGER NOT NULL,
	rolled_back INTEGER NOT NULL DEFAULT 0,
	at TEXT NOT NULL,
	ticket_id INTEGER REFERENCES tickets(id)
);
CREATE TABLE auto_update (id INTEGER PRIMARY KEY CHECK (id = 1), enabled INTEGER NOT NULL);

-- Les événements de mise à jour entrent dans la liste fermée du journal : la table est reconstruite.
CREATE TABLE events_new (
	id INTEGER PRIMARY KEY,
	at TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('erreur_serveur','echec','relance','pause_quota','reprise_quota','bascule','repli_session_neuve','arret_plafond','commande_forcee','maj_debut','maj_reussie','maj_echec','retour_arriere')),
	message TEXT NOT NULL,
	project_id INTEGER REFERENCES projects(id),
	ticket_id INTEGER REFERENCES tickets(id),
	run_id INTEGER REFERENCES runs(id),
	subscription_id INTEGER REFERENCES subscriptions(id)
);
INSERT INTO events_new (id, at, kind, message, project_id, ticket_id, run_id, subscription_id)
	SELECT id, at, kind, message, project_id, ticket_id, run_id, subscription_id FROM events;
DROP TABLE events;
ALTER TABLE events_new RENAME TO events;
CREATE INDEX events_at ON events (at);

-- Les deux actions de mise à jour entrent dans la liste fermée des actions d'usage : la table est reconstruite.
CREATE TABLE usage_actions_new (
	id INTEGER PRIMARY KEY,
	at TEXT NOT NULL,
	screen TEXT NOT NULL CHECK (screen IN ('a_traiter','projets','kanban','fiche','journal','reglages','mesures')),
	part TEXT CHECK (part IS NULL OR part IN ('spec','design','architecture','developpement','revue','recette')),
	action TEXT NOT NULL CHECK (action IN ('ouvrir_ecran','ouvrir_piece','ouvrir_pr','creer_projet','creer_ticket','repondre','valider','demander_modification','renvoyer','relancer','autoriser_ci','mettre_en_pause','reprendre','regler_autonome_ticket','passer_premier','annuler','regler_autonome_projet','regler_fusion','refaire_fiche_lancement','regler_poids','regler_part_machine','ajouter_abonnement','tester_abonnement','remplacer_token','valider_proposition','rejeter_proposition','lancer_audit','relancer_audit','abandonner_audit','regler_maj_auto','lancer_maj')),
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
