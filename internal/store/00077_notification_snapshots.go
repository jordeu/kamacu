package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"

	"github.com/pressly/goose/v3"
)

func init() {
	// The down migration uses the same checksummed reader as batch details.
	goose.AddMigrationContext(upNotificationSnapshots, downNotificationSnapshots)
}

// RollbackNotificationSnapshots requires an existing, offline database. Take
// the exclusive lock before checking the schema and keep it through Goose's
// down step. Avoid creating a new file or changing an unrelated journal mode.
func RollbackNotificationSnapshots(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+
		"?mode=rw&_pragma=locking_mode(EXCLUSIVE)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := configureMigrations(); err != nil {
		return err
	}
	// GetDBVersion creates the version table if missing. Check the target
	// first so an accidental path to a different SQLite file stays untouched.
	if _, err := db.ExecContext(ctx, "SELECT 1 FROM notification_snapshots LIMIT 1"); err != nil {
		return err
	}
	version, err := goose.GetDBVersionContext(ctx, db)
	if err != nil {
		return err
	}
	if version != 77 {
		return fmt.Errorf("expected notification snapshot migration 77, found database version %d", version)
	}
	return goose.DownContext(ctx, db, "migrations")
}

func upNotificationSnapshots(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
		-- An absent row means the original JSON is still in processor_snapshot.
		-- Integer keys keep batch UUIDs and digests out of the membership index.
		CREATE TABLE notification_snapshots (
			id INTEGER PRIMARY KEY CHECK(id>0),
			batch_id TEXT NOT NULL UNIQUE REFERENCES notification_batches(id) ON DELETE CASCADE,
			format INTEGER NOT NULL,
			task_offset INTEGER NOT NULL,
			original_bytes INTEGER NOT NULL,
			checksum BLOB NOT NULL
		);
		CREATE TABLE notification_task_versions (
			id INTEGER PRIMARY KEY,
			digest BLOB NOT NULL UNIQUE,
			payload BLOB NOT NULL
		);
		CREATE TABLE notification_snapshot_tasks (
			snapshot_id INTEGER NOT NULL REFERENCES notification_snapshots(id) ON DELETE CASCADE,
			ordinal INTEGER NOT NULL,
			version_id INTEGER NOT NULL REFERENCES notification_task_versions(id),
			separator TEXT NOT NULL,
			PRIMARY KEY(snapshot_id,ordinal)
		) WITHOUT ROWID;
		CREATE INDEX notification_snapshot_tasks_version ON notification_snapshot_tasks(version_id);
		CREATE TRIGGER notification_task_version_cleanup AFTER DELETE ON notification_snapshot_tasks
		BEGIN
			DELETE FROM notification_task_versions WHERE id=OLD.version_id
				AND NOT EXISTS (SELECT 1 FROM notification_snapshot_tasks WHERE version_id=OLD.version_id);
		END;
		CREATE INDEX notification_card_plans_batch ON notification_card_plans(batch_id) WHERE batch_id IS NOT NULL;
	`)
	return err
}

func downNotificationSnapshots(ctx context.Context, tx *sql.Tx) error {
	var after int64
	for {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT id,batch_id FROM notification_snapshots
			WHERE id>? ORDER BY id LIMIT 1`, after).Scan(&after, &id)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		raw, err := NotificationBatchSnapshot(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("expand notification batch %s: %w", id, err)
		}
		res, err := tx.ExecContext(ctx, `UPDATE notification_batches AS b SET processor_snapshot=?
			WHERE b.id=? AND `+settledNotificationBatch, string(raw), id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("cannot expand unsettled notification batch %s", id)
		}
	}
	_, err := tx.ExecContext(ctx, `
		DROP INDEX notification_card_plans_batch;
		DROP TABLE notification_snapshot_tasks;
		DROP TABLE notification_task_versions;
		DROP TABLE notification_snapshots;
	`)
	return err
}
