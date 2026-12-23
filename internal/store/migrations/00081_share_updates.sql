-- +goose Up
-- Only an explicitly created or enabled link follows the local artifact.
-- The difference between revision and artifacts.revision is the durable queue.
ALTER TABLE cloud_artifact_sources ADD COLUMN auto_update INTEGER NOT NULL DEFAULT 0;
ALTER TABLE cloud_artifact_sources ADD COLUMN remote_version TEXT NOT NULL DEFAULT '';
ALTER TABLE cloud_artifact_sources ADD COLUMN sync_error TEXT NOT NULL DEFAULT '';
ALTER TABLE cloud_artifact_sources ADD COLUMN retry_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX cloud_artifact_updates ON cloud_artifact_sources(scope, retry_at, artifact_id) WHERE auto_update=1;

-- +goose Down
DROP INDEX cloud_artifact_updates;
ALTER TABLE cloud_artifact_sources DROP COLUMN retry_at;
ALTER TABLE cloud_artifact_sources DROP COLUMN sync_error;
ALTER TABLE cloud_artifact_sources DROP COLUMN remote_version;
ALTER TABLE cloud_artifact_sources DROP COLUMN auto_update;
