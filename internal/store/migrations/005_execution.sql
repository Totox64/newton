CREATE TABLE runs_new (
  id INTEGER PRIMARY KEY, ticket_id INTEGER REFERENCES tickets(id),
  project_id INTEGER NOT NULL REFERENCES projects(id),
  subscription_id INTEGER NOT NULL REFERENCES subscriptions(id),
  agent TEXT NOT NULL, model TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, error TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0, input_tokens INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0, cache_read_tokens INTEGER NOT NULL DEFAULT 0,
  cache_creation_tokens INTEGER NOT NULL DEFAULT 0, cost_usd REAL NOT NULL DEFAULT 0,
  started_at TEXT NOT NULL, ended_at TEXT NOT NULL DEFAULT '', verdict TEXT NOT NULL DEFAULT '');
INSERT INTO runs_new (id, ticket_id, project_id, subscription_id, agent, model, session_id, status, error, duration_ms,
  input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens, cost_usd, started_at, ended_at, verdict)
  SELECT r.id, r.ticket_id, t.project_id, r.subscription_id, r.agent, r.model, r.session_id, r.status, r.error, r.duration_ms,
  r.input_tokens, r.output_tokens, r.cache_read_tokens, r.cache_creation_tokens, r.cost_usd, r.started_at, r.ended_at, r.verdict
  FROM runs r JOIN tickets t ON t.id = r.ticket_id;
DROP TABLE runs;
ALTER TABLE runs_new RENAME TO runs;
ALTER TABLE projects ADD COLUMN launch_sheet TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN launch_state TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN launch_error TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN launch_updated_at TEXT NOT NULL DEFAULT '';
ALTER TABLE tickets ADD COLUMN port_base INTEGER NOT NULL DEFAULT 0;
