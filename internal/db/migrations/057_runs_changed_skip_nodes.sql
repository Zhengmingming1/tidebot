-- The runs page filter "Changed" counted every succeeded node run of a workflow task (they
-- carry the task id but are never compared: the task's answer is its workflow run's) and the
-- amendment structurer's runs. The partial index now leaves them out, word for word as the
-- runs list's filter (db.NotTaskAnswerKinds), so the filter and its count still read only it.
DROP INDEX IF EXISTS idx_runs_changed;
CREATE INDEX IF NOT EXISTS idx_runs_changed ON runs(created_at, id, task_id)
  WHERE status = 'succeeded' AND task_id <> '' AND answer_same_as = '' AND result_text <> ''
    AND trigger_kind NOT IN ('workflow', 'amend_structure');
