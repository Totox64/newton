-- Passes of a sheet part that were replaced or erased. The current pass stays in sections.
CREATE TABLE section_passes (
	ticket_id INTEGER NOT NULL REFERENCES tickets(id),
	part TEXT NOT NULL CHECK (part IN ('spec','design','architecture','developpement','revue','recette')),
	number INTEGER NOT NULL,
	content TEXT NOT NULL,
	written_at TEXT NOT NULL,
	PRIMARY KEY (ticket_id, part, number)
);
