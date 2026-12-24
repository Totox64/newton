-- One CI rerun per commit: what it was asked for lives next to the ticket, its events join the closed list.
CREATE TABLE ticket_ci_reruns (
	ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
	sha TEXT NOT NULL,
	checks TEXT NOT NULL
);
CREATE TABLE events_new (
	id INTEGER PRIMARY KEY,
	at TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('erreur_serveur','echec','relance','pause_quota','reprise_quota','bascule','repli_session_neuve','arret_plafond','commande_forcee','maj_debut','maj_reussie','maj_echec','retour_arriere','attente_inactive','relance_ci','relance_ci_verte','relance_ci_echec','relance_ci_impossible')),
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
