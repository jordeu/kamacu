-- +goose Up
-- A linked checkout must not turn into a removable orphan when its last
-- imported task is deleted. Keep protection independent of the task rows.
CREATE TABLE adopted_directories (path TEXT PRIMARY KEY);
ALTER TABLE tasks ADD COLUMN adopted_root TEXT REFERENCES adopted_directories(path);
ALTER TABLE tasks ADD COLUMN pi_import_file TEXT;

-- Existing boards have already been set up, even if later emptied.
INSERT OR IGNORE INTO settings(key,value)
 SELECT 'setup_complete','1' WHERE EXISTS(SELECT 1 FROM projects);

-- A first project can also be created directly from the sidebar or MCP.
-- +goose StatementBegin
CREATE TRIGGER mark_setup_after_project AFTER INSERT ON projects
BEGIN
  INSERT OR IGNORE INTO settings(key,value) VALUES ('setup_complete','1');
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER mark_setup_after_project;
DELETE FROM settings WHERE key='setup_complete';
ALTER TABLE tasks DROP COLUMN pi_import_file;
ALTER TABLE tasks DROP COLUMN adopted_root;
DROP TABLE adopted_directories;
