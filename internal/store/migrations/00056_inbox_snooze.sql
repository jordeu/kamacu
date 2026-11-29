-- +goose Up
ALTER TABLE inbox_questions ADD COLUMN snoozed_until INTEGER;
CREATE INDEX inbox_snoozed_until ON inbox_questions(snoozed_until) WHERE snoozed_until IS NOT NULL;

-- A resolved message can later be reopened as a new request.
-- +goose StatementBegin
CREATE TRIGGER inbox_clear_snooze AFTER UPDATE OF status ON inbox_questions
WHEN NEW.status != 'pending' AND NEW.snoozed_until IS NOT NULL
BEGIN
  UPDATE inbox_questions SET snoozed_until=NULL WHERE id=NEW.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER inbox_clear_snooze;
DROP INDEX inbox_snoozed_until;
ALTER TABLE inbox_questions DROP COLUMN snoozed_until;
