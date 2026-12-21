ALTER TABLE command_measures ADD COLUMN wait_ms INTEGER;
ALTER TABLE command_measures ADD COLUMN weight INTEGER;
CREATE TABLE events (
	id INTEGER PRIMARY KEY,
	at TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('erreur_serveur','echec','relance','pause_quota','reprise_quota','bascule','repli_session_neuve','arret_plafond','commande_forcee')),
	message TEXT NOT NULL,
	project_id INTEGER REFERENCES projects(id),
	ticket_id INTEGER REFERENCES tickets(id),
	run_id INTEGER REFERENCES runs(id),
	subscription_id INTEGER REFERENCES subscriptions(id)
);
CREATE INDEX events_at ON events (at);
CREATE TABLE ticket_returns (
	id INTEGER PRIMARY KEY,
	ticket_id INTEGER NOT NULL REFERENCES tickets(id),
	origin TEXT NOT NULL CHECK (origin IN ('relecteur','testeur','ci','conflit','utilisateur')),
	run_id INTEGER REFERENCES runs(id),
	at TEXT NOT NULL
);
CREATE INDEX ticket_returns_ticket ON ticket_returns (ticket_id);
CREATE VIEW run_questions AS SELECT r.id AS run_id, COUNT(q.id) AS questions FROM runs r LEFT JOIN questions q ON q.run_id = r.id GROUP BY r.id;
