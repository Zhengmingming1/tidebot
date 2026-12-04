-- Where each plugin version came from (local | official | ai-generated). plugins.source
-- used to be overwritten when a version was merely staged, so an official plugin with an
-- unapproved local upload lost its builtin runtime and update badge. The plugin's source
-- now follows its current version; existing current versions take the plugin's source,
-- older versions stay '' (unknown: making them current keeps the plugin's source).
ALTER TABLE plugin_versions ADD COLUMN source TEXT NOT NULL DEFAULT '';

UPDATE plugin_versions
SET source = (SELECT p.source FROM plugins p WHERE p.id = plugin_versions.plugin_id)
WHERE id IN (SELECT current_version_id FROM plugins WHERE current_version_id IS NOT NULL);
