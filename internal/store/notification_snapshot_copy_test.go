package store

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// Optional full-history check. Supply a standalone, pre-migration SQLite
// backup. Only the new files in t.TempDir are ever opened for writing.
func TestNotificationSnapshotsOnBackup(t *testing.T) {
	backup := os.Getenv("KAMACU_NOTIFICATION_SNAPSHOT_BACKUP")
	if backup == "" {
		t.Skip("set KAMACU_NOTIFICATION_SNAPSHOT_BACKUP to a standalone pre-migration backup")
	}
	if _, err := os.Stat(backup + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected a standalone backup without a WAL")
	}
	src, err := os.Open(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "working.db")
	dst, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	size, err := io.Copy(dst, src)
	closeErr := dst.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	before, err := sql.Open("sqlite", "file:"+url.PathEscape(backup)+"?mode=ro&immutable=1")
	if err != nil {
		t.Fatal(err)
	}
	defer before.Close()
	compare := func(db *sql.DB, packed bool) {
		t.Helper()
		rows, err := before.Query("SELECT id,processor_snapshot FROM notification_batches")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		tx, err := db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		var count int
		for rows.Next() {
			var id string
			var want, got []byte
			if err := rows.Scan(&id, &want); err != nil {
				t.Fatal(err)
			}
			if packed {
				got, err = NotificationBatchSnapshot(t.Context(), tx, id)
			} else {
				err = tx.QueryRow("SELECT processor_snapshot FROM notification_batches WHERE id=?", id).Scan(&got)
			}
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("snapshot %d did not round-trip: %v", count, err)
			}
			count++
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := tx.QueryRow("SELECT count(*) FROM notification_batches").Scan(&n); err != nil || n != count || count == 0 {
			t.Fatalf("expected %d batch rows, found %d: %v", count, n, err)
		}
		var integrity string
		if err := tx.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
			t.Fatal("integrity check failed", err)
		}
		if err := tx.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&n); err != nil || n != 0 {
			t.Fatal("foreign key check failed", err)
		}
		t.Logf("%d snapshots matched byte for byte (packed reader=%t)", count, packed)
	}
	db := snapshotDB(t, path)
	packSnapshots(t, db)
	compare(db, true)
	var packed, members, versions int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM notification_snapshots),
		(SELECT count(*) FROM notification_snapshot_tasks),(SELECT count(*) FROM notification_task_versions)`).
		Scan(&packed, &members, &versions); err != nil || packed == 0 {
		t.Fatal("expected packed inputs", err)
	}
	// Measure potential disk savings on a separate disposable file.
	rebuilt := filepath.Join(dir, "rebuilt.db")
	if _, err := db.Exec("VACUUM INTO ?", rebuilt); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(rebuilt)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d packed, %d memberships, %d versions. Original %.2f MiB, rebuilt %.2f MiB",
		packed, members, versions, float64(size)/(1<<20), float64(info.Size())/(1<<20))
	restored, err := Open(rebuilt)
	if err != nil {
		t.Fatal(err)
	}
	compare(restored, true)
	if err := restored.Close(); err != nil {
		t.Fatal(err)
	}
	if err := RollbackNotificationSnapshots(t.Context(), rebuilt); err != nil {
		t.Fatal(err)
	}
	legacy, err := Open(rebuilt)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	compare(legacy, false)
}
