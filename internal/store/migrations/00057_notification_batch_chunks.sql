-- +goose Up
ALTER TABLE notification_batches ADD COLUMN parent_batch_id TEXT REFERENCES notification_batches(id);
CREATE INDEX notification_batches_parent ON notification_batches(parent_batch_id) WHERE parent_batch_id IS NOT NULL;
DROP INDEX notification_batch_active;
CREATE UNIQUE INDEX notification_batch_active ON notification_batches((1))
WHERE parent_batch_id IS NULL AND status IN ('queued','running');

-- +goose Down
DROP INDEX notification_batch_active;
-- Older builds consider every completed batch a publication. Keep the actual
-- child publications eligible for repair and exclude their aggregate parent.
UPDATE notification_batches AS parent SET status='failed',
error='Processing was split into separate batches. See their saved results.'
WHERE EXISTS(SELECT 1 FROM notification_batches chunk WHERE chunk.parent_batch_id=parent.id);
UPDATE notification_batches SET status='failed',error='Processing was interrupted. Pending notifications were kept.'
WHERE parent_batch_id IS NOT NULL AND status IN ('queued','running');
DROP INDEX notification_batches_parent;
ALTER TABLE notification_batches DROP COLUMN parent_batch_id;
CREATE UNIQUE INDEX notification_batch_active ON notification_batches((1)) WHERE status IN ('queued','running');
