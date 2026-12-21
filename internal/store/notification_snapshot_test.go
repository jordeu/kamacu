package store

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

func snapshotDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := configureMigrations(); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", 77); err != nil {
		t.Fatal(err)
	}
	return db
}

func insertSnapshot(t *testing.T, db *sql.DB, id, status, raw string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO notification_batches(id,status,created_at,updated_at,processor_snapshot)
		VALUES(?,?,1,2,?)`, id, status, raw); err != nil {
		t.Fatal(err)
	}
}

func checkSnapshot(t *testing.T, db *sql.DB, id, want string) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	got, err := NotificationBatchSnapshot(t.Context(), tx, id)
	if err != nil || string(got) != want {
		t.Fatalf("reading batch %s: got %q, want %q, err=%v", id, got, want, err)
	}
}

func checkSnapshotCounts(t *testing.T, db *sql.DB, snapshots, members, versions int) {
	t.Helper()
	var got [3]int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM notification_snapshots),
		(SELECT count(*) FROM notification_snapshot_tasks),(SELECT count(*) FROM notification_task_versions)`).
		Scan(&got[0], &got[1], &got[2]); err != nil {
		t.Fatal(err)
	}
	if want := [3]int{snapshots, members, versions}; got != want {
		t.Fatalf("snapshots, memberships, versions: got %v, want %v", got, want)
	}
}

func packSnapshots(t *testing.T, db *sql.DB) {
	t.Helper()
	var cursor int64
	for {
		next, err := PackNextNotificationSnapshot(t.Context(), db, cursor)
		if errors.Is(err, sql.ErrNoRows) {
			return
		}
		if err != nil || next <= cursor {
			t.Fatalf("pack after %d: next=%d err=%v", cursor, next, err)
		}
		cursor = next
	}
}

func TestNotificationSnapshotsKeepExactVersionsAndOrder(t *testing.T) {
	db := snapshotDB(t, filepath.Join(t.TempDir(), "snapshots.db"))
	const a = `{"id":7, "description":"done ], [{ \"tasks\" \u00e9","work":[{"n":1e+2}]}`
	const b = `{"id":7,"description":"done ], [{ \"tasks\" é","work":[{"n":100}]}`
	const c = `{"id":7,"description":"new revision"}`
	const first = " \n" + `{"subjects":[{"x":"🔖","tasks":[{"id":99}]}],"t\u0061sks" : [ ` +
		a + " \n,  " + b + ",\t" + a + ` ],"tail":{"tasks":[]}} `
	const second = `{"tasks":[` + c + "," + a + `]}`
	insertSnapshot(t, db, "one", "completed", first)
	insertSnapshot(t, db, "two", "failed", second)
	checkSnapshot(t, db, "one", first)
	packSnapshots(t, db)
	packSnapshots(t, db)
	checkSnapshotCounts(t, db, 2, 5, 3)
	checkSnapshot(t, db, "one", first)
	checkSnapshot(t, db, "two", second)

	var nested, empty, updated int
	if err := db.QueryRow(`SELECT json_extract(processor_snapshot,'$.subjects[0].tasks[0].id'),
		json_array_length(processor_snapshot,'$.tasks'),updated_at FROM notification_batches WHERE id='one'`).
		Scan(&nested, &empty, &updated); err != nil || nested != 99 || empty != 0 || updated != 2 {
		t.Fatal("packing changed evidence, retained tasks or changed timestamp", nested, empty, updated, err)
	}
	// The same version is repeated in one batch and shared by another.
	if _, err := db.Exec(`DELETE FROM notification_batches WHERE id='one'`); err != nil {
		t.Fatal(err)
	}
	checkSnapshotCounts(t, db, 1, 2, 2)
	checkSnapshot(t, db, "two", second)
	if _, err := db.Exec(`DELETE FROM notification_batches WHERE id='two'`); err != nil {
		t.Fatal(err)
	}
	checkSnapshotCounts(t, db, 0, 0, 0)
}

func TestNotificationSnapshotLeavesUnknownInputsAlone(t *testing.T) {
	for _, raw := range []string{
		`{}`, `not JSON`, `[{"tasks":[{}]}]`, `{"tasks":[]}`, `{"tasks":null}`, `{"tasks":{"x":1}}`,
		`{"subjects":[{"tasks":[{}]}]}`, `{"tasks":[{},null]}`, `{"tasks":[{},[]]}`, `{"tasks":[{},1]}`,
		`{"tasks":[{}],"tasks":[{}]}`, `{"tasks":[{}],"t\u0061sks":[]}`, `{"tasks":[{}]}{}`, `{"tasks":[{}]`,
		`{"tasks":[{}],"format_version":2}`, `{"format":"future","tasks":[{}]}`,
	} {
		if tasks := snapshotTasks([]byte(raw)); len(tasks) != 0 {
			t.Errorf("unexpectedly recognized %q", raw)
		}
	}
}

func TestNotificationSnapshotRejectsChangedOrUnsettledInput(t *testing.T) {
	db := snapshotDB(t, filepath.Join(t.TempDir(), "snapshots.db"))
	const raw = `{"tasks":[{"title":"initial"}]}`
	insertSnapshot(t, db, "parent", "queued", raw)
	if _, err := db.Exec(`INSERT INTO notification_batches(id,parent_batch_id,status,created_at,updated_at,processor_snapshot)
		VALUES ('child','parent','completed',1,1,?)`, raw); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"queued", "running"} {
		if _, err := db.Exec(`UPDATE notification_batches SET status=? WHERE id='parent'`, status); err != nil {
			t.Fatal(err)
		}
		packSnapshots(t, db)
		if err := packNotificationSnapshot(t.Context(), db, "parent", []byte(raw)); err != nil {
			t.Fatal(err)
		}
		checkSnapshotCounts(t, db, 0, 0, 0)
	}
	const newer = `{"tasks":[{"title":"after refresh"}]}`
	if _, err := db.Exec(`UPDATE notification_batches SET status='failed',processor_snapshot=? WHERE id='parent'`, newer); err != nil {
		t.Fatal(err)
	}
	if err := packNotificationSnapshot(t.Context(), db, "parent", []byte(raw)); err != nil {
		t.Fatal(err)
	}
	checkSnapshotCounts(t, db, 0, 0, 0)
	packSnapshots(t, db)
	checkSnapshotCounts(t, db, 2, 2, 2)
	checkSnapshot(t, db, "parent", newer)
	checkSnapshot(t, db, "child", raw)
}

func TestNotificationSnapshotDigestRequiresEqualBytes(t *testing.T) {
	db := snapshotDB(t, filepath.Join(t.TempDir(), "snapshots.db"))
	const raw = `{"tasks":[{"id":1}]}`
	insertSnapshot(t, db, "one", "failed", raw)
	sum := sha256.Sum256([]byte(`{"id":1}`))
	if _, err := db.Exec(`INSERT INTO notification_task_versions(digest,payload) VALUES(?,?)`, sum[:], []byte(`{"id":2}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := PackNextNotificationSnapshot(t.Context(), db, 0); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatal("accepted different bytes for the same digest", err)
	}
	checkSnapshotCounts(t, db, 0, 0, 1)
	checkSnapshot(t, db, "one", raw)
}

func TestNotificationSnapshotInterruptedBackfillAndDowngrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshots.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := configureMigrations(); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", 76); err != nil {
		t.Fatal(err)
	}
	const one = `{"tasks":[{"id":1}]}`
	const two = `{"tasks":[{"id":1}, {"id":2}]}`
	const legacy = `{"format":3,"tasks":[{"id":3}]}`
	insertSnapshot(t, db, "one", "completed", one)
	insertSnapshot(t, db, "two", "failed", two)
	insertSnapshot(t, db, "legacy", "completed", legacy)
	if err := goose.UpTo(db, "migrations", 77); err != nil {
		t.Fatal(err)
	}
	checkSnapshotCounts(t, db, 0, 0, 0)
	cursor, err := PackNextNotificationSnapshot(t.Context(), db, 0)
	if err != nil {
		t.Fatal(err)
	}
	checkSnapshotCounts(t, db, 1, 1, 1)
	// Damage the second write inside its transaction. The round-trip check
	// must reject it and leave the first commit and original input intact.
	if _, err := db.Exec(`CREATE TRIGGER damage_member AFTER INSERT ON notification_snapshot_tasks
		WHEN NEW.ordinal=1 BEGIN UPDATE notification_snapshot_tasks SET separator=' '
		WHERE snapshot_id=NEW.snapshot_id AND ordinal=1; END`); err != nil {
		t.Fatal(err)
	}
	if _, err := PackNextNotificationSnapshot(t.Context(), db, cursor); err == nil {
		t.Fatal("committed incomplete data")
	}
	checkSnapshotCounts(t, db, 1, 1, 1)
	checkSnapshot(t, db, "one", one)
	checkSnapshot(t, db, "two", two)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = snapshotDB(t, path)
	if _, err := db.Exec(`DROP TRIGGER damage_member`); err != nil {
		t.Fatal(err)
	}
	packSnapshots(t, db)
	checkSnapshotCounts(t, db, 2, 3, 2)
	checkSnapshot(t, db, "legacy", legacy)

	// A damaged or unknown representation must never be treated as raw
	// JSON by the reader or discarded by the downgrade.
	for _, damage := range []string{
		`UPDATE notification_snapshots SET task_offset=-1`,
		`UPDATE notification_snapshots SET original_bytes=original_bytes+1`,
		`UPDATE notification_snapshots SET checksum=zeroblob(32)`,
		`UPDATE notification_task_versions SET payload=CAST('{"id":9}' AS BLOB)`,
		`DELETE FROM notification_snapshot_tasks WHERE ordinal=0`,
	} {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(damage); err != nil {
			t.Fatal(err)
		}
		if _, err := NotificationBatchSnapshot(t.Context(), tx, "two"); err == nil {
			t.Fatalf("read corrupt input after %s", damage)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE notification_snapshots SET format=999 WHERE batch_id='two'`); err != nil {
		t.Fatal(err)
	}
	if err := goose.Down(db, "migrations"); err == nil {
		t.Fatal("downgrade discarded an unsupported snapshot format")
	}
	checkSnapshotCounts(t, db, 2, 3, 2)
	checkSnapshot(t, db, "one", one)
	if _, err := db.Exec(`UPDATE notification_snapshots SET format=1 WHERE batch_id='two'`); err != nil {
		t.Fatal(err)
	}
	if err := goose.Down(db, "migrations"); err != nil {
		t.Fatal(err)
	}
	if version, err := goose.GetDBVersion(db); err != nil || version != 76 {
		t.Fatalf("expected migration 76 after rollback, got %d: %v", version, err)
	}
	for id, want := range map[string]string{"one": one, "two": two, "legacy": legacy} {
		var got string
		if err := db.QueryRow(`SELECT processor_snapshot FROM notification_batches WHERE id=?`, id).Scan(&got); err != nil || got != want {
			t.Fatalf("legacy reader after rollback for %s: %q, %v", id, got, err)
		}
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	checkSnapshotCounts(t, db, 0, 0, 0)
	checkSnapshot(t, db, "two", two)
}
