-- +goose Up
ALTER TABLE workspaces ADD COLUMN usage_panels TEXT NOT NULL DEFAULT '["claude"]'
    CHECK (json_valid(usage_panels) AND json_type(usage_panels) = 'array');

-- +goose Down
ALTER TABLE workspaces DROP COLUMN usage_panels;
