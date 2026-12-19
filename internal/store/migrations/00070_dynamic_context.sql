-- +goose Up
-- NULL leaves old snapshots and the default/pinned recurrence contract intact.
ALTER TABLE tasks ADD COLUMN context_decision TEXT;
ALTER TABLE tasks ADD COLUMN context_template TEXT;

-- +goose Down
ALTER TABLE tasks DROP COLUMN context_template;
ALTER TABLE tasks DROP COLUMN context_decision;
