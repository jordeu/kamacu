package store

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestTelegramReviewChoicesRefreshesDeliveredReviewRequests(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "telegram.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	goose.SetBaseFS(migrationsFS)
	if err = goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err = goose.UpTo(db, "migrations", 61); err != nil {
		t.Fatal(err)
	}
	review := `[{"id":"both","label":"Review both","action":{"version":1,"actions":[{"id":"review","kind":"start_reviews","project_id":1,"pr_numbers":[1360,1361]}]}}]`
	insert := func(id, opts string) {
		t.Helper()
		_, err := db.Exec(`INSERT INTO inbox_questions(id,session_id,created_session_id,request_key,summary,context,question,options,status,origin,kind,created_at,updated_at,heartbeat_at)
            VALUES(?,'',?,?,'Summary','Context','Question',?,'pending','notification','question',1,1,1)`, id, id, id, opts)
		if err != nil {
			t.Fatal(err)
		}
	}
	insert("unpaired-backlog", review)
	if _, err = db.Exec("UPDATE telegram_config SET enabled=1,chat_id=42,user_id=42"); err != nil {
		t.Fatal(err)
	}
	insert("review", review)
	insert("archived", review)
	insert("other", `[{"action":{"version":1,"actions":[{"kind":"start_reviews"},{"kind":"close_session"}]}}]`)
	insert("invalid-json", `[`)
	insert("plain-option", `["start_reviews"]`)
	insert("plain-action", `[{"action":{"version":1,"actions":["start_reviews"]}}]`)
	if _, err = db.Exec("UPDATE telegram_messages SET message_id=rowid+100"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE inbox_questions SET status='answered' WHERE id='archived'"); err != nil {
		t.Fatal(err)
	}
	if err = Migrate(db); err != nil {
		t.Fatal(err)
	}
	var queued string
	var total, pending int
	if err = db.QueryRow("SELECT count(*),count(*) FILTER(WHERE message_id IS NULL),max(question_id) FILTER(WHERE message_id IS NULL) FROM telegram_messages").Scan(&total, &pending, &queued); err != nil || total != 5 || pending != 1 || queued != "review" {
		t.Fatal(total, pending, queued, err)
	}
}
