package store

import (
	"testing"

	"github.com/pressly/goose/v3"
)

func TestCodexQuestionsMigration(t *testing.T) {
	db := inboxIndexDB(t, 77)
	const insert = `INSERT INTO inbox_questions(id,origin,session_id,created_session_id,request_key,summary,context,question,options,status,created_at,updated_at,heartbeat_at)
		VALUES(?,?,'s','s',?,'Report','Details','Format?','[]','pending',1,1,1)`
	if _, err := db.Exec(insert, "a", "observer", "a"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", 78); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"q1", "q2"} {
		if _, err := db.Exec(insert, id, "codex", id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(insert, "b", "observer", "b"); err == nil {
		t.Fatal("allowed two foreground questions")
	}
	if _, err := db.Exec(insert, "c", "codex", "q1"); err == nil {
		t.Fatal("allowed duplicate rollout key")
	}
	if err := goose.DownTo(db, "migrations", 77); err != nil {
		t.Fatal(err)
	}
	var pending, archived int
	if err := db.QueryRow(`SELECT COUNT(*) FILTER (WHERE id='a' AND status='pending'),
		COUNT(*) FILTER (WHERE origin='codex' AND status='unanswered' AND reason='superseded') FROM inbox_questions`).Scan(&pending, &archived); err != nil || pending != 1 || archived != 2 {
		t.Fatal(err, pending, archived)
	}
	if _, err := db.Exec(insert, "d", "codex", "d"); err == nil {
		t.Fatal("previous index was not restored")
	}
}
