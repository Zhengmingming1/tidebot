-- Plugins › Health and /metrics show the 7-day run duration p50 / p95. Reading duration_ms
-- for every run of the week went through idx_runs_created_id and then the table row (with
-- its prompt and answer) per run. Carrying duration_ms at the end of the same index lets it
-- answer alone; the runs list still sorts by its (created_at, id) prefix, and no extra index
-- is added (a separate one cost ~60 bytes per run, this ~4).
DROP INDEX IF EXISTS idx_runs_created_id;
CREATE INDEX IF NOT EXISTS idx_runs_created_id ON runs(created_at, id, duration_ms);
