package store

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestNotificationBatchChunksDowngradeKeepsChildPublications(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "notifications.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO notification_batches(id,parent_batch_id,status,created_at,updated_at)
		VALUES('finished',NULL,'completed',1,1),('published','finished','completed',1,1),
		('active',NULL,'running',2,2),('interrupted','active','running',2,2)`); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(db, "migrations", 56); err != nil {
		t.Fatal(err)
	}
	var published, failed int
	if err := db.QueryRow(`SELECT count(CASE WHEN status='completed' AND id='published' THEN 1 END),
		count(CASE WHEN status='failed' THEN 1 END) FROM notification_batches`).Scan(&published, &failed); err != nil {
		t.Fatal(err)
	}
	if published != 1 || failed != 3 {
		t.Fatalf("downgrade misclassified aggregate runs or lost actual results: published=%d failed=%d", published, failed)
	}
}
