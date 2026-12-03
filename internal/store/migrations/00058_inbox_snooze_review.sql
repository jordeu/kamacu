-- +goose Up
ALTER TABLE inbox_questions ADD COLUMN snooze_archive_reason TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE inbox_questions DROP COLUMN snooze_archive_reason;
