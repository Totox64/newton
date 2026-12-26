-- Spacing of the suspensions for automatic updates: the delay set by the user, and which update attempts were
-- automatic. The two suspension events join the closed list.
CREATE TABLE suspend_delay (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	hours INTEGER NOT NULL CHECK (hours BETWEEN 0 AND 24)
);
CREATE TABLE auto_update_attempts (
	attempt TEXT PRIMARY KEY
);
CREATE TABLE events_new (
	id INTEGER PRIMARY KEY,
	at TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('erreur_serveur','echec','relance','pause_quota','reprise_quota','bascule','repli_session_neuve','arret_plafond','commande_forcee','maj_debut','maj_reussie','maj_echec','retour_arriere','attente_inactive','relance_ci','relance_ci_verte','relance_ci_echec','relance_ci_impossible','suspension_debut','suspension_fin')),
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
