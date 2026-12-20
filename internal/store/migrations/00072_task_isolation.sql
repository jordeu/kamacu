-- +goose Up
-- Explicit Off must survive an inherited On. Unset child scopes inherit.
CREATE TABLE isolation_settings (
  id INTEGER PRIMARY KEY CHECK(id=1),
  enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0,1)),
  revision INTEGER NOT NULL DEFAULT 1
);
INSERT INTO isolation_settings(id) VALUES(1);

CREATE TABLE isolation_workspaces (
  workspace_id INTEGER PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
  enabled INTEGER NOT NULL CHECK(enabled IN (0,1))
);
CREATE TABLE isolation_projects (
  project_id INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
  enabled INTEGER CHECK(enabled IN (0,1)),
  access TEXT NOT NULL DEFAULT '{}'
);

-- A deleted reference must never silently follow a recycled project ID.
-- +goose StatementBegin
CREATE TRIGGER isolation_project_removed BEFORE DELETE ON projects BEGIN
  UPDATE isolation_projects SET access=json_remove(access,'$.reference')
    WHERE json_extract(access,'$.reference')=OLD.id;
  UPDATE isolation_settings SET revision=revision+1 WHERE id=1;
END;
-- +goose StatementEnd

-- The worktree can be replaced without changing the task ID. Never reuse
-- a private disk for another checkout, user selection or task generation.
CREATE TABLE task_machines (
  task_id INTEGER PRIMARY KEY REFERENCES tasks(id) ON DELETE RESTRICT,
  machine_id TEXT NOT NULL UNIQUE,
  project_id INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  working_dir TEXT NOT NULL,
  fingerprint TEXT NOT NULL,
  initialized INTEGER NOT NULL DEFAULT 0,
  needs_stop INTEGER NOT NULL DEFAULT 0,
  lease_until INTEGER NOT NULL DEFAULT 0,
  connection_stamp TEXT NOT NULL DEFAULT '',
  staged_files INTEGER NOT NULL DEFAULT 0,
  excluded_files INTEGER NOT NULL DEFAULT 0,
  conversation TEXT NOT NULL DEFAULT ''
);

-- +goose Down
DROP TRIGGER isolation_project_removed;
DROP TABLE task_machines;
DROP TABLE isolation_projects;
DROP TABLE isolation_workspaces;
DROP TABLE isolation_settings;
