-- +goose Up
ALTER TABLE inbox_questions ADD COLUMN answer_session_id TEXT NOT NULL DEFAULT '';

-- A question's revision only orders edits to that question. Publication,
-- snooze and visibility can also change without an edit. Keep a single durable
-- cursor and only the latest change per question, in the writer's transaction.
ALTER TABLE inbox_questions ADD COLUMN change_seq INTEGER NOT NULL DEFAULT 0;
UPDATE inbox_questions SET change_seq=rowid WHERE status='pending';
CREATE TABLE inbox_change_clock (seq INTEGER NOT NULL);
INSERT INTO inbox_change_clock SELECT COALESCE(MAX(change_seq),0) FROM inbox_questions;
CREATE INDEX inbox_pending_changes ON inbox_questions(change_seq)
 WHERE status='pending' AND publishing=0 AND hidden=0 AND snoozed_until IS NULL;

-- Every insert also sets queue_position via inbox_enqueue. Track that write
-- and subsequent requeues, as well as edits and transitions into/out of Pending.
-- +goose StatementBegin
CREATE TRIGGER inbox_pending_change
AFTER UPDATE OF queue_position, revision, status, publishing, hidden, snoozed_until ON inbox_questions
WHEN (OLD.status='pending' OR NEW.status='pending') AND
 (OLD.queue_position!=NEW.queue_position OR OLD.revision!=NEW.revision OR
  OLD.status!=NEW.status OR OLD.publishing!=NEW.publishing OR
  OLD.hidden!=NEW.hidden OR OLD.snoozed_until IS NOT NEW.snoozed_until)
BEGIN
 UPDATE inbox_change_clock SET seq=seq+1;
 UPDATE inbox_questions SET change_seq=(SELECT seq FROM inbox_change_clock) WHERE id=NEW.id;
END;
-- +goose StatementEnd

-- A task deletion can cascade to its messages.
-- +goose StatementBegin
CREATE TRIGGER inbox_pending_delete AFTER DELETE ON inbox_questions WHEN OLD.status='pending'
BEGIN
 UPDATE inbox_change_clock SET seq=seq+1;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER inbox_pending_delete;
DROP TRIGGER inbox_pending_change;
DROP INDEX inbox_pending_changes;
DROP TABLE inbox_change_clock;
ALTER TABLE inbox_questions DROP COLUMN change_seq;
ALTER TABLE inbox_questions DROP COLUMN answer_session_id;
