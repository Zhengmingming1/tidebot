-- Per workflow run started by a task, the id of the task's earlier succeeded workflow run
-- whose answer (its ends' outputs) was the same (empty: changed, first, or not compared),
-- as runs.answer_same_as is for a skill run. The execution page shows it.
ALTER TABLE workflow_runs ADD COLUMN answer_same_as TEXT NOT NULL DEFAULT '';
