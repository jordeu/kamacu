-- +goose Up
-- A live Codex turn can have several queued questions and a separate
-- foreground prompt. Each queued item uses the existing unique request key.
DROP INDEX inbox_one_pending_session;
CREATE UNIQUE INDEX inbox_one_pending_session ON inbox_questions(session_id)
 WHERE status='pending' AND origin NOT IN ('notification','codex');

-- +goose Down
-- Older monitors cannot reconcile the queue. Retain the cards as history.
UPDATE inbox_questions SET status='unanswered',reason='superseded',hidden=0,
 snoozed_until=NULL,revision=revision+1,updated_at=CAST(unixepoch('subsec')*1000 AS INTEGER)
 WHERE status='pending' AND origin='codex';
DROP INDEX inbox_one_pending_session;
CREATE UNIQUE INDEX inbox_one_pending_session ON inbox_questions(session_id)
 WHERE status='pending' AND origin!='notification';
