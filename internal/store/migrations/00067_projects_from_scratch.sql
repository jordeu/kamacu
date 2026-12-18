-- +goose Up
-- A project started from scratch can acquire a Git repository later. Keep
-- each task's original directory separate from removable Git worktrees.
ALTER TABLE projects ADD COLUMN from_scratch INTEGER NOT NULL DEFAULT 0
    CHECK (from_scratch IN (0, 1) AND (from_scratch = 0 OR managed = 0));
ALTER TABLE tasks ADD COLUMN project_folder TEXT
    CHECK (project_folder IS NULL OR (worktree_path IS NULL AND branch IS NULL AND adopted_root IS NULL));
ALTER TABLE tasks ADD COLUMN working_dir TEXT GENERATED ALWAYS AS (COALESCE(worktree_path, project_folder)) VIRTUAL;

-- +goose Down
ALTER TABLE tasks DROP COLUMN working_dir;
ALTER TABLE tasks DROP COLUMN project_folder;
ALTER TABLE projects DROP COLUMN from_scratch;
