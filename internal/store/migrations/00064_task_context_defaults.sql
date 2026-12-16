-- +goose Up
-- Existing snapshots have unknown intent. Preserve them as explicit selections.
ALTER TABLE tasks ADD COLUMN context_uses_defaults INTEGER NOT NULL DEFAULT 0 CHECK (context_uses_defaults IN (0, 1));

-- +goose Down
ALTER TABLE tasks DROP COLUMN context_uses_defaults;
