-- Fifth audit step, "selection": the closed list of passes lives in the table, which is rebuilt. with_selection is 0
-- for audits closed before it existed, so that they are displayed as before; open ones end with the selection.
CREATE TABLE audits_new (
	id INTEGER PRIMARY KEY,
	project_id INTEGER NOT NULL REFERENCES projects(id),
	auto INTEGER NOT NULL DEFAULT 0,
	state TEXT NOT NULL DEFAULT 'idle' CHECK (state IN ('idle','running','failed','done','abandoned')),
	pass TEXT NOT NULL DEFAULT 'fiabilite' CHECK (pass IN ('fiabilite','usage','tokens','ergonomie','selection')),
	tries INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	created INTEGER NOT NULL DEFAULT 0,
	discarded INTEGER NOT NULL DEFAULT 0,
	started_at INTEGER NOT NULL, -- Unix nanoseconds
	ended_at INTEGER NOT NULL DEFAULT 0, -- Unix nanoseconds, 0 while the audit is neither finished nor stopped
	with_selection INTEGER NOT NULL DEFAULT 1
);
INSERT INTO audits_new (id, project_id, auto, state, pass, tries, error, created, discarded, started_at, ended_at, with_selection)
	SELECT id, project_id, auto, state, pass, tries, error, created, discarded, started_at, ended_at,
		state IN ('idle','running','failed') FROM audits;
DROP TABLE audits;
ALTER TABLE audits_new RENAME TO audits;

-- Subjects found by a pass and neither created nor discarded yet. Those of the open audit are its findings, those of
-- earlier audits are the reserve: nothing has to be moved from one to the other.
CREATE TABLE audit_candidates (
	id INTEGER PRIMARY KEY,
	audit_id INTEGER NOT NULL REFERENCES audits(id),
	pass TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('feature','bug')),
	title TEXT NOT NULL,
	description TEXT NOT NULL,
	capture BLOB -- PNG of an ergonomics candidate, NULL without one
);
