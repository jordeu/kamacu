package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
)

const notificationSnapshotFormat = 1

// NotificationBatchSnapshot returns the original input, including its exact
// spelling and whitespace. Read the metadata and members in the same transaction
// as the other batch details, so a concurrent pack cannot mix representations.
func NotificationBatchSnapshot(ctx context.Context, tx *sql.Tx, batchID string) ([]byte, error) {
	var raw, checksum []byte
	var snapshotID int64
	var format, offset, size int
	err := tx.QueryRowContext(ctx, `SELECT b.processor_snapshot,COALESCE(s.id,0),COALESCE(s.format,0),
		COALESCE(s.task_offset,0),COALESCE(s.original_bytes,0),s.checksum
		FROM notification_batches b LEFT JOIN notification_snapshots s ON s.batch_id=b.id
		WHERE b.id=?`, batchID).Scan(&raw, &snapshotID, &format, &offset, &size, &checksum)
	if err != nil || snapshotID == 0 {
		return raw, err
	}
	if format != notificationSnapshotFormat {
		return nil, fmt.Errorf("unsupported notification snapshot format %d", format)
	}
	if offset <= 0 || offset >= len(raw) || size <= len(raw) {
		return nil, errors.New("invalid notification snapshot bounds")
	}

	rows, err := tx.QueryContext(ctx, `SELECT m.ordinal,m.separator,v.payload
		FROM notification_snapshot_tasks m JOIN notification_task_versions v ON v.id=m.version_id
		WHERE m.snapshot_id=? ORDER BY m.ordinal`, snapshotID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// Do not let a corrupt length dictate an unbounded allocation.
	out := make([]byte, 0, min(size, 8<<20))
	out = append(out, raw[:offset]...)
	for i := 0; rows.Next(); i++ {
		var ordinal int
		var separator, payload sql.RawBytes
		if err = rows.Scan(&ordinal, &separator, &payload); err != nil {
			return nil, err
		}
		if ordinal != i || len(out)+len(separator)+len(payload) > size {
			return nil, errors.New("invalid notification snapshot membership")
		}
		out = append(out, separator...)
		out = append(out, payload...)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	out = append(out, raw[offset:]...)
	sum := sha256.Sum256(out)
	if len(out) != size || !bytes.Equal(checksum, sum[:]) {
		return nil, errors.New("notification snapshot length or checksum mismatch")
	}
	return out, nil
}
