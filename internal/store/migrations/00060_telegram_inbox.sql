-- +goose Up
CREATE TABLE telegram_config (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    enabled INTEGER NOT NULL DEFAULT 0,
    bot TEXT NOT NULL DEFAULT '',
    chat_id INTEGER NOT NULL DEFAULT 0,
    user_id INTEGER NOT NULL DEFAULT 0,
    pair_hash TEXT NOT NULL DEFAULT '',
    pair_until INTEGER NOT NULL DEFAULT 0,
    next_update INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0,
    feedback_update INTEGER NOT NULL DEFAULT -1,
    feedback_text TEXT NOT NULL DEFAULT ''
);
INSERT INTO telegram_config(id) VALUES(1);

-- Each visible episode has one current revision. NULL means awaiting delivery.
CREATE TABLE telegram_messages (
    question_id TEXT PRIMARY KEY REFERENCES inbox_questions(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL,
    message_id INTEGER UNIQUE
);
CREATE INDEX telegram_unsent ON telegram_messages(message_id) WHERE message_id IS NULL;

-- The visibility predicate matches the Inbox's visiblePending. Capture the change
-- in the writer's transaction, including publication, snooze and presence changes.
-- +goose StatementBegin
CREATE TRIGGER telegram_new AFTER INSERT ON inbox_questions
WHEN NEW.publishing=0 AND NEW.hidden=0 AND NEW.status='pending' AND NEW.snoozed_until IS NULL
 AND EXISTS(SELECT 1 FROM telegram_config WHERE enabled=1 AND chat_id!=0)
BEGIN
    INSERT INTO telegram_messages(question_id, revision) VALUES(NEW.id, NEW.revision);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER telegram_visible AFTER UPDATE OF publishing,hidden,status,snoozed_until,revision ON inbox_questions
WHEN NEW.publishing=0 AND NEW.hidden=0 AND NEW.status='pending' AND NEW.snoozed_until IS NULL
 AND EXISTS(SELECT 1 FROM telegram_config WHERE enabled=1 AND chat_id!=0)
 AND (OLD.publishing!=0 OR OLD.hidden!=0 OR OLD.status!='pending' OR OLD.snoozed_until IS NOT NULL
      OR (NEW.revision!=OLD.revision AND EXISTS(SELECT 1 FROM telegram_messages WHERE question_id=NEW.id)))
BEGIN
    INSERT INTO telegram_messages(question_id, revision) VALUES(NEW.id, NEW.revision)
    ON CONFLICT(question_id) DO UPDATE SET revision=excluded.revision, message_id=NULL;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER telegram_hidden AFTER UPDATE OF publishing,hidden,status,snoozed_until ON inbox_questions
WHEN NEW.publishing!=0 OR NEW.hidden!=0 OR NEW.status!='pending' OR NEW.snoozed_until IS NOT NULL
BEGIN
    DELETE FROM telegram_messages WHERE question_id=NEW.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER telegram_hidden;
DROP TRIGGER telegram_visible;
DROP TRIGGER telegram_new;
DROP TABLE telegram_messages;
DROP TABLE telegram_config;
