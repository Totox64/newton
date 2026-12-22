-- Dernier projet consulté dans le navigateur : la barre du haut y mène. Une seule ligne.
CREATE TABLE last_project (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	project_id INTEGER NOT NULL REFERENCES projects(id)
);
