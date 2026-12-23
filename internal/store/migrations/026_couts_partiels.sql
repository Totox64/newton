-- partial_costs marks the runs whose cost is incomplete: no row means runs.cost_usd is the cost of the run.
-- 'inconnu': the run was cut before any result (cost_usd is 0); 'minimum': cost_usd misses what followed the last result.
-- Nothing is backfilled: earlier runs keep their values.
CREATE TABLE partial_costs (
  run_id INTEGER PRIMARY KEY REFERENCES runs(id),
  kind   TEXT NOT NULL CHECK (kind IN ('inconnu', 'minimum'))
);
