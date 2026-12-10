-- +goose Up
ALTER TABLE telegram_messages ADD COLUMN retry_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE telegram_messages ADD COLUMN generation INTEGER NOT NULL DEFAULT 0;

-- Hiding and showing a question can recreate its queue entry at the same
-- inbox revision. An in-flight Telegram send belongs to the original entry.
-- +goose StatementBegin
CREATE TRIGGER telegram_message_generation AFTER INSERT ON telegram_messages
BEGIN
    UPDATE telegram_messages SET generation=random() WHERE question_id=NEW.question_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER telegram_message_retry_reset AFTER UPDATE OF revision ON telegram_messages
WHEN NEW.revision!=OLD.revision AND OLD.retry_at!=0
BEGIN
    UPDATE telegram_messages SET retry_at=0 WHERE question_id=NEW.question_id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER telegram_message_retry_reset;
DROP TRIGGER telegram_message_generation;
ALTER TABLE telegram_messages DROP COLUMN generation;
ALTER TABLE telegram_messages DROP COLUMN retry_at;
