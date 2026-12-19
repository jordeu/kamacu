-- +goose Up
ALTER TABLE projects ADD COLUMN notifications_muted INTEGER NOT NULL DEFAULT 0 CHECK (notifications_muted IN (0,1));
ALTER TABLE workspaces ADD COLUMN notifications_muted INTEGER NOT NULL DEFAULT 0 CHECK (notifications_muted IN (0,1));
ALTER TABLE notification_events ADD COLUMN muted INTEGER NOT NULL DEFAULT 0 CHECK (muted IN (0,1));

-- A source thread belongs to a repository. If several projects share it, a
-- mute lasts until the last matching project or workspace lifts its mute.
CREATE VIEW muted_notification_repositories AS
 SELECT p.github_repo COLLATE NOCASE AS repository
 FROM projects p JOIN workspaces w ON w.id=p.workspace_id
 WHERE p.github_repo!='' AND (p.notifications_muted OR w.notifications_muted);

-- GitHub can deliver an update after unmuting, or return its comments again
-- on a later update. Keep the intervals in GitHub's timestamp precision.
CREATE TABLE notification_mute_periods (
 repository TEXT COLLATE NOCASE NOT NULL,
 started_at INTEGER NOT NULL DEFAULT (unixepoch()),
 ended_at INTEGER
);
CREATE UNIQUE INDEX notification_active_mute ON notification_mute_periods(repository) WHERE ended_at IS NULL;
CREATE INDEX notification_mute_history ON notification_mute_periods(repository,ended_at);
-- A workspace mute touches each linked repository once.
CREATE INDEX notification_pending_repository ON notification_events(json_extract(payload,'$.repository') COLLATE NOCASE)
 WHERE raw_status='pending' AND json_valid(payload);

-- Keep the intervals in the same transaction as changes to workspace
-- membership and repository links, including project imports and removals.
-- +goose StatementBegin
CREATE TRIGGER project_mute_insert AFTER INSERT ON projects WHEN NEW.github_repo IS NOT NULL
BEGIN
 INSERT INTO notification_mute_periods(repository)
 SELECT repository FROM muted_notification_repositories WHERE repository=NEW.github_repo
 ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER project_mute_update AFTER UPDATE OF notifications_muted,workspace_id,github_repo ON projects
BEGIN
 UPDATE notification_mute_periods SET ended_at=unixepoch()
 WHERE ended_at IS NULL AND repository=OLD.github_repo
 AND repository NOT IN (SELECT repository FROM muted_notification_repositories);
 INSERT INTO notification_mute_periods(repository)
 SELECT repository FROM muted_notification_repositories WHERE repository=NEW.github_repo
 ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER project_mute_delete AFTER DELETE ON projects WHEN OLD.github_repo IS NOT NULL
BEGIN
 UPDATE notification_mute_periods SET ended_at=unixepoch()
 WHERE ended_at IS NULL AND repository=OLD.github_repo
 AND repository NOT IN (SELECT repository FROM muted_notification_repositories);
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER workspace_mute_update AFTER UPDATE OF notifications_muted ON workspaces
WHEN NEW.notifications_muted!=OLD.notifications_muted
BEGIN
 UPDATE notification_mute_periods SET ended_at=unixepoch()
 WHERE NOT NEW.notifications_muted AND ended_at IS NULL
 AND repository NOT IN (SELECT repository FROM muted_notification_repositories);
 INSERT INTO notification_mute_periods(repository)
 SELECT github_repo FROM projects WHERE NEW.notifications_muted AND workspace_id=NEW.id AND github_repo!=''
 ON CONFLICT DO NOTHING;
END;
-- +goose StatementEnd

-- Archiving increments the revision so a running batch can never publish a
-- stale proposal, even if the user unmutes before the model returns.
-- +goose StatementBegin
CREATE TRIGGER mute_pending_notifications AFTER INSERT ON notification_mute_periods
WHEN NEW.ended_at IS NULL
BEGIN
 UPDATE notification_events SET raw_status='archived',state='ignored',muted=1,
  raw_revision=raw_revision+1,force_replay=0,captured_rules=NULL,last_error=''
 WHERE raw_status='pending' AND json_valid(payload) AND json_extract(payload,'$.repository')=NEW.repository COLLATE NOCASE;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER mute_incoming_notifications AFTER INSERT ON notification_events
WHEN NEW.raw_status='pending' AND EXISTS (
 SELECT 1 FROM notification_mute_periods
 WHERE repository=json_extract(NEW.payload,'$.repository')
 AND (ended_at IS NULL OR (unixepoch(NEW.version)>=started_at AND unixepoch(NEW.version)<ended_at)))
BEGIN
 UPDATE notification_events SET raw_status='archived',state='ignored',muted=1 WHERE id=NEW.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER mute_incoming_notifications;
DROP TRIGGER mute_pending_notifications;
DROP TRIGGER workspace_mute_update;
DROP TRIGGER project_mute_delete;
DROP TRIGGER project_mute_update;
DROP TRIGGER project_mute_insert;
DROP INDEX notification_pending_repository;
DROP TABLE notification_mute_periods;
DROP VIEW muted_notification_repositories;
ALTER TABLE notification_events DROP COLUMN muted;
ALTER TABLE workspaces DROP COLUMN notifications_muted;
ALTER TABLE projects DROP COLUMN notifications_muted;
