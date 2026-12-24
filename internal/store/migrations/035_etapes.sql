-- Progress of a first realisation split into several Développeur runs: total steps of the architecture (0 once all are
-- done, or when unknown) and steps done by the previous runs.
CREATE TABLE ticket_steps (
	ticket_id INTEGER PRIMARY KEY REFERENCES tickets(id),
	total     INTEGER NOT NULL,
	done      INTEGER NOT NULL
);
