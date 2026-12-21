CREATE TABLE project_subscriptions (
	project_id INTEGER NOT NULL REFERENCES projects(id),
	subscription_id INTEGER NOT NULL REFERENCES subscriptions(id),
	weight INTEGER NOT NULL CHECK (weight BETWEEN 0 AND 5),
	PRIMARY KEY (project_id, subscription_id)
);
