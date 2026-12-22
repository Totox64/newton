-- session_costs garde, par exécution, le cumul de la session rendu par le CLI (usd).
-- runs.cost_usd est le coût propre de l'exécution. La reprise suivante se calcule à partir du cumul.
-- Aucune reprise de données : pour une exécution antérieure, runs.cost_usd est déjà un cumul.
CREATE TABLE session_costs (
  run_id INTEGER PRIMARY KEY REFERENCES runs(id),
  usd    REAL NOT NULL
);
