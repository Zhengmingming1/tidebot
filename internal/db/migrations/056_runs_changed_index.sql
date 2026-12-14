-- Runs page filter "Changed": succeeded task runs whose final answer differed from the
-- task's previous one (or was its first). A partial index keeps that filter and its count
-- off the runs table itself (rows carry answers of up to 128 KB). The runs list repeats
-- these terms word for word so SQLite can use it.
CREATE INDEX IF NOT EXISTS idx_runs_changed ON runs(created_at, id, task_id)
  WHERE status = 'succeeded' AND task_id <> '' AND answer_same_as = '' AND result_text <> '';
