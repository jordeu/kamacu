-- +goose Up
-- M001 gate follow-up: relocate claude's extra-params from a global setting
-- (agent_extra_params) onto the agents row, so the Claude agent is configured
-- wholly in its edit dialog (Name + Command + Extra parameters) rather than
-- split across a global Settings section. Custom agents ignore the column
-- (their flags live in the command template).
--
ALTER TABLE agents ADD COLUMN extra_params TEXT NOT NULL DEFAULT '';

-- Import legacy flags only when introducing the column. Once it exists,
-- an empty value may mean the user explicitly cleared the flags.
UPDATE agents SET extra_params = settings.value
FROM settings
WHERE settings.key = 'agent_extra_params'
  AND agents.engine = 'claude' AND agents.is_system = 1;

-- +goose Down
ALTER TABLE agents DROP COLUMN extra_params;
