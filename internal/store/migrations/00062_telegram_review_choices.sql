-- +goose Up
-- Deliver a fresh copy with buttons for review requests previously sent as
-- informational messages. Only current deliveries exist in telegram_messages.
UPDATE telegram_messages SET message_id=NULL, retry_at=0
WHERE message_id IS NOT NULL AND EXISTS (
    SELECT 1 FROM inbox_questions q,
        json_each(CASE WHEN json_valid(q.options) THEN q.options ELSE '[]' END) AS opt
    WHERE q.id=telegram_messages.question_id AND q.revision=telegram_messages.revision
      AND q.origin='notification' AND q.kind='question' AND q.status='pending'
      AND q.hidden=0 AND q.publishing=0 AND q.snoozed_until IS NULL
      AND q.reason!='operational_failure' AND q.delivery_status!='uncertain'
      AND opt.type='object'
      AND json_extract(opt.value,'$.action.version')=1
      AND json_type(opt.value,'$.action.actions')='array'
      AND json_array_length(opt.value,'$.action.actions')>0
      AND NOT EXISTS (
          SELECT 1 FROM json_each(opt.value,'$.action.actions') AS op
          WHERE CASE WHEN op.type='object' THEN json_extract(op.value,'$.kind') END IS NOT 'start_reviews'
      )
);

-- +goose Down
-- Deliveries made after upgrade cannot be undone.
SELECT 1;
