-- +goose Up
-- The single-column time indexes also order ties by rowid (insertion order).
CREATE INDEX inbox_archived_updated ON inbox_questions(updated_at DESC, id DESC)
 WHERE publishing=0 AND status!='pending';
CREATE INDEX inbox_archived_created ON inbox_questions(created_at)
 WHERE publishing=0 AND status!='pending';
CREATE INDEX inbox_history_created ON inbox_questions(created_at)
 WHERE publishing=0 AND hidden=0;
CREATE INDEX projects_github_repo_lower ON projects(lower(github_repo));

CREATE INDEX session_work_task_recency ON session_work(task_id, state_observed_at DESC);
CREATE INDEX notification_batches_latest ON notification_batches(created_at)
 WHERE parent_batch_id IS NULL;
CREATE INDEX notification_batches_queued ON notification_batches(created_at)
 WHERE parent_batch_id IS NULL AND status='queued';

-- +goose Down
DROP INDEX notification_batches_queued;
DROP INDEX notification_batches_latest;
DROP INDEX session_work_task_recency;
DROP INDEX projects_github_repo_lower;
DROP INDEX inbox_history_created;
DROP INDEX inbox_archived_created;
DROP INDEX inbox_archived_updated;
