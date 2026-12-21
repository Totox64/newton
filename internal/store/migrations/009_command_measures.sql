CREATE TABLE command_measures (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id INTEGER NOT NULL REFERENCES runs(id),
	ticket_id INTEGER REFERENCES tickets(id),
	project_id INTEGER NOT NULL REFERENCES projects(id),
	command TEXT NOT NULL,
	started_at TEXT NOT NULL,
	duration_ms INTEGER NOT NULL,
	peak_bytes INTEGER,
	cpu_ms INTEGER,
	oom_kills INTEGER
);
CREATE INDEX command_measures_run ON command_measures (run_id);
