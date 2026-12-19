package store

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestNotificationMutesMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notifications.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", 67); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects(name,repo_path,github_repo) VALUES('Local','/repo','acme/repo');
		INSERT INTO notification_sources(id,provider,name,config,checkpoint,created_at) VALUES('s','github','GitHub','{}','',0);
		INSERT INTO notification_events(source_id,external_id,version,payload,created_at)
		VALUES('s','1','v1','{"repository":"ACME/Repo"}',1)`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	var initial bool
	if err := db.QueryRow(`SELECT NOT p.notifications_muted AND NOT w.notifications_muted AND NOT e.muted AND e.raw_status='pending'
		FROM projects p JOIN workspaces w ON w.id=p.workspace_id CROSS JOIN notification_events e`).Scan(&initial); err != nil || !initial {
		t.Fatalf("migration changed existing settings or events: %v", err)
	}
	if _, err := db.Exec(`UPDATE workspaces SET notifications_muted=1`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err := Migrate(reopened); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Exec(`INSERT INTO notification_events(source_id,external_id,version,payload,created_at)
		VALUES('s','1','v2','{"repository":"acme/repo"}',2)`); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := reopened.QueryRow(`SELECT count(*) FROM notification_events WHERE muted AND raw_status='archived'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected mute to survive reopening: count=%d, err=%v", count, err)
	}
	if err := goose.DownTo(reopened, "migrations", 67); err != nil {
		t.Fatal(err)
	}
	if err := reopened.QueryRow(`SELECT count(*) FROM notification_events WHERE state='ignored' AND raw_status='archived'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("rollback lost or requeued archived events: count=%d, err=%v", count, err)
	}
}
