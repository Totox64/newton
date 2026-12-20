CREATE TABLE IF NOT EXISTS subscriptions (
  id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, token TEXT NOT NULL,
  quota_status TEXT NOT NULL DEFAULT '',
  five_hour_util REAL NOT NULL DEFAULT 0, five_hour_resets_at INTEGER NOT NULL DEFAULT 0,
  seven_day_util REAL NOT NULL DEFAULT 0, seven_day_resets_at INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS projects (
  id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, remote_url TEXT NOT NULL,
  default_branch TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS tickets (
  id INTEGER PRIMARY KEY, project_id INTEGER NOT NULL REFERENCES projects(id),
  kind TEXT NOT NULL CHECK (kind IN ('feature','bug')),
  title TEXT NOT NULL, description TEXT NOT NULL,
  step TEXT NOT NULL DEFAULT 'backlog', state TEXT NOT NULL DEFAULT 'idle',
  branch TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sections (
  ticket_id INTEGER NOT NULL REFERENCES tickets(id),
  part TEXT NOT NULL CHECK (part IN ('spec','design','architecture','developpement','revue','recette')),
  content TEXT NOT NULL, updated_at TEXT NOT NULL, PRIMARY KEY (ticket_id, part));
CREATE TABLE IF NOT EXISTS runs (
  id INTEGER PRIMARY KEY, ticket_id INTEGER NOT NULL REFERENCES tickets(id),
  subscription_id INTEGER NOT NULL REFERENCES subscriptions(id),
  agent TEXT NOT NULL, model TEXT NOT NULL, session_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, error TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0, input_tokens INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0, cache_read_tokens INTEGER NOT NULL DEFAULT 0,
  cache_creation_tokens INTEGER NOT NULL DEFAULT 0, cost_usd REAL NOT NULL DEFAULT 0,
  started_at TEXT NOT NULL, ended_at TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS questions (
  id INTEGER PRIMARY KEY, ticket_id INTEGER NOT NULL REFERENCES tickets(id),
  run_id INTEGER NOT NULL REFERENCES runs(id), text TEXT NOT NULL,
  answer TEXT NOT NULL DEFAULT '', asked_at TEXT NOT NULL, answered_at TEXT NOT NULL DEFAULT '');
