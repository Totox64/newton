-- A conflict with the main branch can now be found before the review or the acceptance test: it has its own run
-- cause and return origin. Both closed lists are widened by rebuilding their table.
CREATE TABLE run_launches_new (
	run_id INTEGER PRIMARY KEY REFERENCES runs(id),
	cause TEXT NOT NULL CHECK (cause IN
		('premiere','relecteur','testeur','ci','conflit','conflit anticipé','utilisateur','modification','hors ticket','inconnue')),
	motive TEXT NOT NULL CHECK (motive IN ('normal','question','relance','reprise','inconnu'))
);
INSERT INTO run_launches_new (run_id, cause, motive) SELECT run_id, cause, motive FROM run_launches;
DROP TABLE run_launches;
ALTER TABLE run_launches_new RENAME TO run_launches;
CREATE TABLE ticket_returns_new (
	id INTEGER PRIMARY KEY,
	ticket_id INTEGER NOT NULL REFERENCES tickets(id),
	origin TEXT NOT NULL CHECK (origin IN ('relecteur','testeur','ci','conflit','conflit anticipé','utilisateur')),
	run_id INTEGER REFERENCES runs(id),
	at TEXT NOT NULL
);
INSERT INTO ticket_returns_new (id, ticket_id, origin, run_id, at) SELECT id, ticket_id, origin, run_id, at FROM ticket_returns;
DROP TABLE ticket_returns;
ALTER TABLE ticket_returns_new RENAME TO ticket_returns;
CREATE INDEX ticket_returns_ticket ON ticket_returns (ticket_id);
CREATE INDEX ticket_returns_at ON ticket_returns (at);
-- While a ticket integrates the main branch after an early conflict: the agent that was about to start, and the cause
-- the ticket had before. Empty or no row: no early conflict in progress.
CREATE TABLE ticket_early_conflicts (
	ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
	agent TEXT NOT NULL,
	cause TEXT NOT NULL
);
