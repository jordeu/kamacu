package store

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestInboxChangesUpgrade(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", 68); err != nil {
		t.Fatal(err)
	}
	const insert = `INSERT INTO inbox_questions(id,session_id,created_session_id,request_key,summary,context,question,options,status,created_at,updated_at,heartbeat_at)
		VALUES(?,?,?,'key','Summary','Context','Question','[]','pending',1,1,1)`
	for _, id := range []string{"a", "b", "archived"} {
		if _, err := db.Exec(insert, id, id, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE inbox_questions SET status='answered',answer='Yes',answer_source='inbox' WHERE id='archived'`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
	var first, second, cursor int64
	if err := db.QueryRow(`SELECT MIN(change_seq),MAX(change_seq),(SELECT seq FROM inbox_change_clock) FROM inbox_questions WHERE status='pending'`).Scan(&first, &second, &cursor); err != nil || first <= 0 || first >= second || second != cursor {
		t.Fatal(first, second, cursor, err)
	}
	var source, session, answer string
	if err := db.QueryRow(`SELECT answer_source,answer_session_id,answer FROM inbox_questions WHERE id='archived'`).Scan(&source, &session, &answer); err != nil || source != "inbox" || session != "" || answer != "Yes" {
		t.Fatal(source, session, answer, err)
	}
	if _, err := db.Exec(insert, "new", "new", "new"); err != nil {
		t.Fatal(err)
	}
	var next int64
	if err := db.QueryRow(`SELECT change_seq FROM inbox_questions WHERE id='new'`).Scan(&next); err != nil || next <= cursor {
		t.Fatal(next, err)
	}
	if err := goose.DownTo(db, "migrations", 68); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db); err != nil {
		t.Fatal(err)
	}
}
