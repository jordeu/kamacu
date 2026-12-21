-- +goose Up
-- Find the batches for a thread without scanning every event of its source.
-- The existing batch membership primary key is ordered in the other direction.
CREATE INDEX notification_events_subject ON notification_events(source_id, json_extract(payload, '$.url'))
 WHERE json_valid(payload);
CREATE INDEX notification_batch_events_event ON notification_batch_events(event_id, batch_id);

-- +goose Down
DROP INDEX notification_batch_events_event;
DROP INDEX notification_events_subject;
