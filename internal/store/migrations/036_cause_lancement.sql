-- Why each run was launched: the cycle of work it belongs to (cause) and what started it (motive). A run copies both
-- from its ticket when it starts. Side tables: runs and tickets keep their shape.
-- A run without a row was recorded before: it reads as unknown, nothing is deduced from the history.
CREATE TABLE run_launches (
	run_id INTEGER PRIMARY KEY REFERENCES runs(id),
	cause TEXT NOT NULL CHECK (cause IN
		('premiere','relecteur','testeur','ci','conflit','utilisateur','modification','hors ticket','inconnue')),
	motive TEXT NOT NULL CHECK (motive IN ('normal','question','relance','reprise','inconnu'))
);
-- What the next run of a ticket will copy. Empty or no row: not known yet.
CREATE TABLE ticket_launches (
	ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
	cause TEXT NOT NULL,
	motive TEXT NOT NULL
);
