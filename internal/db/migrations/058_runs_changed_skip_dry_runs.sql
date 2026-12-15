-- Dry runs carry the task id but run in a copy of the work folder, maybe with an edit not
-- adopted yet: they are not the task's answer (db.NotTaskAnswerKinds). The "Changed" filter
-- listed them, and the next scheduled run was compared with a dry run's answer. The partial
-- index leaves them out, word for word as the runs list's filter; a dry run's own stored
-- verdict is cleared (it is no longer compared).
DROP INDEX IF EXISTS idx_runs_changed;
UPDATE runs SET answer_same_as = '' WHERE trigger_kind = 'dry_run' AND answer_same_as <> '';
CREATE INDEX IF NOT EXISTS idx_runs_changed ON runs(created_at, id, task_id)
  WHERE status = 'succeeded' AND task_id <> '' AND answer_same_as = '' AND result_text <> ''
    AND trigger_kind NOT IN ('workflow', 'amend_structure', 'dry_run');
