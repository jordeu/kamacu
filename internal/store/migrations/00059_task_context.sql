-- +goose Up
ALTER TABLE tasks ADD COLUMN context_selection TEXT;
ALTER TABLE tasks ADD COLUMN context_key TEXT;
ALTER TABLE tasks ADD COLUMN context_error TEXT;

CREATE TABLE workspace_context_owners (
  owner_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
  generation TEXT NOT NULL DEFAULT (lower(hex(randomblob(16))))
);
CREATE TABLE project_context_owners (
  owner_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
  generation TEXT NOT NULL DEFAULT (lower(hex(randomblob(16))))
);
INSERT INTO workspace_context_owners(owner_id) SELECT id FROM workspaces;
-- +goose StatementBegin
CREATE TRIGGER init_workspace_context AFTER INSERT ON workspaces BEGIN
  INSERT INTO workspace_context_owners(owner_id) VALUES (NEW.id);
END;
-- +goose StatementEnd

INSERT INTO project_context_owners(owner_id) SELECT id FROM projects;
-- +goose StatementBegin
CREATE TRIGGER init_project_context AFTER INSERT ON projects BEGIN
  INSERT INTO project_context_owners(owner_id) VALUES (NEW.id);
END;
-- +goose StatementEnd

CREATE TABLE discarded_task_contexts (
  task_id INTEGER NOT NULL,
  generation TEXT PRIMARY KEY
);
-- +goose StatementBegin
CREATE TRIGGER discard_task_context AFTER DELETE ON tasks WHEN OLD.context_key IS NOT NULL BEGIN
  INSERT INTO discarded_task_contexts VALUES (OLD.id, OLD.context_key);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER discard_task_context;
DROP TABLE discarded_task_contexts;
DROP TRIGGER init_project_context;
DROP TABLE project_context_owners;
DROP TRIGGER init_workspace_context;
DROP TABLE workspace_context_owners;
ALTER TABLE tasks DROP COLUMN context_error;
ALTER TABLE tasks DROP COLUMN context_key;
ALTER TABLE tasks DROP COLUMN context_selection;
