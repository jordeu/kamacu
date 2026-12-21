package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"io"
)

// ApplyNotificationBatch commits 'completed' before FinalizePublication runs.
// Wait for the whole request (including independently published chunks) to
// settle. Recheck this condition under the write lock before changing the input.
const settledNotificationBatch = `b.status IN ('completed','failed') AND NOT EXISTS (
	SELECT 1 FROM notification_batches related
	WHERE (related.id=COALESCE(b.parent_batch_id,b.id) OR related.parent_batch_id=COALESCE(b.parent_batch_id,b.id))
	AND (related.status NOT IN ('completed','failed') OR EXISTS (
		SELECT 1 FROM notification_card_plans p JOIN inbox_questions q ON q.id=p.question_id
		WHERE p.batch_id=related.id AND q.publishing=1
	))
)`

type snapshotTask struct {
	start, end int
	digest     [sha256.Size]byte
}

// Only the unversioned JSON object with a top-level array of task objects
// is understood. Leave malformed, ambiguous, empty and other inputs alone.
func snapshotTasks(raw []byte) []snapshotTask {
	d := jsontext.NewDecoder(bytes.NewBuffer(raw))
	if tok, err := d.ReadToken(); err != nil || tok.Kind() != '{' {
		return nil
	}
	var tasks []snapshotTask
	for d.PeekKind() != '}' {
		name, err := d.ReadToken()
		if err != nil {
			return nil
		}
		switch name.String() {
		case "version", "format", "format_version", "snapshot_version", "snapshot_format":
			return nil
		case "tasks":
			if tok, err := d.ReadToken(); err != nil || tok.Kind() != '[' {
				return nil
			}
			for d.PeekKind() != ']' {
				value, err := d.ReadValue()
				if err != nil || value.Kind() != '{' {
					return nil
				}
				end := int(d.InputOffset())
				tasks = append(tasks, snapshotTask{end - len(value), end, sha256.Sum256(value)})
			}
			if _, err := d.ReadToken(); err != nil {
				return nil
			}
		default:
			if err := d.SkipValue(); err != nil {
				return nil
			}
		}
	}
	if _, err := d.ReadToken(); err != nil {
		return nil
	}
	if _, err := d.ReadToken(); err != io.EOF {
		return nil
	}
	return tasks
}

// PackNextNotificationSnapshot processes at most one input. The cursor is
// local to a pass. The committed snapshot rows are the durable resume point.
// Restart at zero after sql.ErrNoRows to revisit newly settled or skipped rows.
func PackNextNotificationSnapshot(ctx context.Context, db *sql.DB, after int64) (int64, error) {
	var cursor int64
	var id string
	var raw []byte
	err := db.QueryRowContext(ctx, `SELECT b.rowid,b.id,b.processor_snapshot FROM notification_batches b
		WHERE b.rowid>? AND NOT EXISTS (SELECT 1 FROM notification_snapshots WHERE batch_id=b.id)
		AND octet_length(b.processor_snapshot)>2 AND `+settledNotificationBatch+`
		ORDER BY b.rowid LIMIT 1`, after).Scan(&cursor, &id, &raw)
	if err != nil {
		return 0, err
	}
	return cursor, packNotificationSnapshot(ctx, db, id, raw)
}

func packNotificationSnapshot(ctx context.Context, db *sql.DB, id string, raw []byte) error {
	// Parsing and hashing can take longer than a database request. Do both
	// before acquiring Kamacu's shared connection for the write transaction.
	tasks := snapshotTasks(raw)
	if len(tasks) == 0 {
		return nil
	}
	offset := tasks[0].start
	remaining := bytes.Join([][]byte{raw[:offset], raw[tasks[len(tasks)-1].end:]}, nil)
	sum := sha256.Sum256(raw)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var snapshotID int64
	err = tx.QueryRowContext(ctx, `INSERT INTO notification_snapshots(batch_id,format,task_offset,original_bytes,checksum)
		SELECT b.id,?,?,?,? FROM notification_batches b
		WHERE b.id=? AND b.processor_snapshot=? AND `+settledNotificationBatch+`
		AND NOT EXISTS (SELECT 1 FROM notification_snapshots WHERE batch_id=b.id)
		RETURNING id`, notificationSnapshotFormat, offset, len(raw), sum[:], id, string(raw)).Scan(&snapshotID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // The batch changed while parsing, or another worker packed it.
	}
	if err != nil {
		return err
	}
	if err := storeSnapshotTasks(ctx, tx, snapshotID, raw, tasks); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE notification_batches SET processor_snapshot=? WHERE id=?`, string(remaining), id); err != nil {
		return err
	}
	// Verify the actual stored rows through the detail reader before the
	// replacement can become visible. Any failure rolls back the entire batch.
	restored, err := NotificationBatchSnapshot(ctx, tx, id)
	if err != nil {
		return err
	}
	if !bytes.Equal(restored, raw) {
		return errors.New("notification snapshot did not round-trip")
	}
	return tx.Commit()
}

func storeSnapshotTasks(ctx context.Context, tx *sql.Tx, snapshotID int64, raw []byte, tasks []snapshotTask) error {
	lookup, err := tx.PrepareContext(ctx, `SELECT id,payload=? FROM notification_task_versions WHERE digest=?`)
	if err != nil {
		return err
	}
	defer lookup.Close()
	member, err := tx.PrepareContext(ctx, `INSERT INTO notification_snapshot_tasks(snapshot_id,ordinal,version_id,separator) VALUES(?,?,?,?)`)
	if err != nil {
		return err
	}
	defer member.Close()
	prev := tasks[0].start
	for ordinal, task := range tasks {
		payload := raw[task.start:task.end]
		var versionID int64
		var equal bool
		err = lookup.QueryRowContext(ctx, payload, task.digest[:]).Scan(&versionID, &equal)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			insert, err := tx.ExecContext(ctx, `INSERT INTO notification_task_versions(digest,payload) VALUES(?,?)`, task.digest[:], payload)
			if err != nil {
				return err
			}
			versionID, err = insert.LastInsertId()
			if err != nil {
				return err
			}
		case err != nil:
			return err
		case !equal:
			return errors.New("notification task digest matches different bytes")
		}
		// Keep every comma and space between objects, including pretty JSON.
		if _, err := member.ExecContext(ctx, snapshotID, ordinal, versionID, string(raw[prev:task.start])); err != nil {
			return err
		}
		prev = task.end
	}
	return nil
}
