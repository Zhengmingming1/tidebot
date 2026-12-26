-- What started this workflow run (cron, retry, manual, button, webhook,
-- file_change, plugin…; 'manual' for a run started by hand from the workflow
-- page). Node runs all carry trigger_kind 'workflow', so the execution and
-- history pages could not tell a scheduled run from a manual or webhook one.
-- Existing runs started by hand (no task) are filled as 'manual'; existing
-- task runs stay '' (unknown) and the pages show no trigger for them.
ALTER TABLE workflow_runs ADD COLUMN trigger_kind TEXT NOT NULL DEFAULT '';

UPDATE workflow_runs SET trigger_kind = 'manual' WHERE task_id = '' AND trigger_kind = '';
