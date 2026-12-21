-- +goose Up
ALTER TABLE tasks ADD COLUMN antigravity_session_id TEXT;
ALTER TABLE global_task ADD COLUMN antigravity_session_id TEXT;

-- A custom command with the same display name must keep its identity.
INSERT INTO agents (name, command, engine, is_system, model_argument)
SELECT candidate, 'agy', 'antigravity', 1, '--model {{model}}'
FROM (
    SELECT 'Google Antigravity' AS candidate, 0 AS preference
    UNION ALL SELECT 'Google Antigravity (built-in)', 1
    UNION ALL SELECT 'Google Antigravity (built-in ' || id || ')', id + 1 FROM agents
)
WHERE NOT EXISTS (SELECT 1 FROM agents WHERE name = candidate COLLATE NOCASE)
  AND NOT EXISTS (SELECT 1 FROM agents WHERE engine = 'antigravity' AND is_system = 1)
ORDER BY preference LIMIT 1;

-- +goose Down
UPDATE agents SET engine = 'custom', is_system = 0 WHERE engine = 'antigravity' AND is_system = 1;
ALTER TABLE global_task DROP COLUMN antigravity_session_id;
ALTER TABLE tasks DROP COLUMN antigravity_session_id;
