-- GitHub now merges the pull requests and their discussion threads send the ticket back to the Developer.
-- What Newton knows of the pull request of a ticket: why GitHub refused to merge it by itself, whether its CI is
-- over ('', 'verte' or 'sans ci'), and the discussion threads given to the Developer (JSON). No row: nothing known.
CREATE TABLE ticket_pulls (
	ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
	refusal TEXT NOT NULL,
	ready TEXT NOT NULL CHECK (ready IN ('','verte','sans ci')),
	threads TEXT NOT NULL
);
-- Three closed lists are widened by rebuilding their table: two events, one run cause and one return origin.
CREATE TABLE events_new (
	id INTEGER PRIMARY KEY,
	at TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('erreur_serveur','echec','relance','pause_quota','reprise_quota','bascule','repli_session_neuve','arret_plafond','commande_forcee','maj_debut','maj_reussie','maj_echec','retour_arriere','attente_inactive','relance_ci','relance_ci_verte','relance_ci_echec','relance_ci_impossible','suspension_debut','suspension_fin','fusion_auto_refusee','retour_discussion')),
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
CREATE TABLE run_launches_new (
	run_id INTEGER PRIMARY KEY REFERENCES runs(id),
	cause TEXT NOT NULL CHECK (cause IN
		('premiere','relecteur','testeur','ci','conflit','conflit anticipé','discussion','utilisateur','modification','hors ticket','inconnue')),
	motive TEXT NOT NULL CHECK (motive IN ('normal','question','relance','reprise','inconnu'))
);
INSERT INTO run_launches_new (run_id, cause, motive) SELECT run_id, cause, motive FROM run_launches;
DROP TABLE run_launches;
ALTER TABLE run_launches_new RENAME TO run_launches;
CREATE TABLE ticket_returns_new (
	id INTEGER PRIMARY KEY,
	ticket_id INTEGER NOT NULL REFERENCES tickets(id),
	origin TEXT NOT NULL CHECK (origin IN ('relecteur','testeur','ci','conflit','conflit anticipé','discussion','utilisateur')),
	run_id INTEGER REFERENCES runs(id),
	at TEXT NOT NULL
);
INSERT INTO ticket_returns_new (id, ticket_id, origin, run_id, at) SELECT id, ticket_id, origin, run_id, at FROM ticket_returns;
DROP TABLE ticket_returns;
ALTER TABLE ticket_returns_new RENAME TO ticket_returns;
CREATE INDEX ticket_returns_ticket ON ticket_returns (ticket_id);
CREATE INDEX ticket_returns_at ON ticket_returns (at);
