package store

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestNotificationSubjectHistoryMigration(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", 72); err != nil {
		t.Fatal(err)
	}
	// Older event payloads have no JSON constraint. A damaged archived event
	// must not prevent an upgrade or remove a valid thread from the index.
	if _, err := db.Exec(`INSERT INTO notification_sources(id,provider,name,config,checkpoint,created_at)
		VALUES('s','github','GitHub','{}','',0);
		INSERT INTO notification_events(id,source_id,external_id,version,payload,created_at,raw_status)
		VALUES(1,'s','1','v1','{"url":"thread"}',1,'archived'),(2,'s','2','v2','broken',2,'archived');
		INSERT INTO notification_batches(id,status,created_at,updated_at) VALUES('b','completed',1,1);
		INSERT INTO notification_batch_events VALUES('b',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	var batch string
	if err := db.QueryRow(`SELECT be.batch_id FROM notification_events ev INDEXED BY notification_events_subject
		JOIN notification_batch_events be INDEXED BY notification_batch_events_event ON be.event_id=ev.id
		WHERE ev.source_id='s' AND json_valid(ev.payload) AND json_extract(ev.payload,'$.url')='thread'`).Scan(&batch); err != nil || batch != "b" {
		t.Fatalf("indexed lookup after migration: batch=%q err=%v", batch, err)
	}
	if err := goose.DownTo(db, "migrations", 72); err != nil {
		t.Fatal(err)
	}
	var archived int
	if err := db.QueryRow(`SELECT count(*) FROM notification_events WHERE raw_status='archived'`).Scan(&archived); err != nil || archived != 2 {
		t.Fatalf("rollback changed archived events: count=%d err=%v", archived, err)
	}
}
