-- Record when a proposal's canary started. The canary comparison used the
-- proposal's created_at (and no version filter), so a proposal that waited
-- while another one ran as canary inherited that canary's runs, and production
-- runs from before the canary counted as its baseline. Running canaries take
-- the canary pointer's time (whole seconds, padded to the fixed 9-digit layout
-- canary_runs uses), else created_at; other rows stay empty.
ALTER TABLE skill_proposals ADD COLUMN canary_started_at TEXT NOT NULL DEFAULT '';

UPDATE skill_proposals
SET canary_started_at = COALESCE((
  SELECT CASE WHEN length(p.updated_at) = 20 AND p.updated_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]Z'
              THEN substr(p.updated_at, 1, 19) || '.000000000Z' ELSE p.updated_at END
  FROM pointers p
  WHERE p.entity_type = 'skill' AND p.entity_id = skill_proposals.skill_id AND p.name = 'canary'
    AND p.version_id = skill_proposals.version_id AND p.updated_at >= substr(skill_proposals.created_at, 1, 19)
), created_at)
WHERE status = 'canary' AND canary_started_at = '';
