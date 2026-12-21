package store

import (
	"database/sql"
	"log"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/pressly/goose/v3"
)

func inboxIndexDB(t testing.TB, version int64) *sql.DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", version); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestInboxReadIndexesMigration(t *testing.T) {
	db := inboxIndexDB(t, 75)
	if _, err := db.Exec(`INSERT INTO inbox_questions(id,session_id,created_session_id,request_key,summary,context,question,options,status,created_at,updated_at,heartbeat_at)
		VALUES('a','s','s','a','S','C','Q','[]','answered',1,2,1),('z','s','s','z','S','C','Q','[]','answered',1,2,1)`); err != nil {
		t.Fatal(err)
	}
	for _, version := range []int64{76, 75, 76} {
		var err error
		if version == 76 {
			err = goose.UpTo(db, "migrations", version)
		} else {
			err = goose.DownTo(db, "migrations", version)
		}
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE type='index' AND name IN (
			'inbox_archived_updated','inbox_archived_created','inbox_history_created','projects_github_repo_lower',
			'session_work_task_recency','notification_batches_latest','notification_batches_queued')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if version == 76 && n != 7 || version == 75 && n != 0 {
			t.Fatalf("version %d: %d read indexes", version, n)
		}
		var ids string
		if err := db.QueryRow(`SELECT group_concat(id) FROM (SELECT id FROM inbox_questions
			WHERE publishing=0 AND status!='pending' ORDER BY updated_at DESC,id DESC)`).Scan(&ids); err != nil || ids != "z,a" {
			t.Fatalf("version %d: archived rows %q, err=%v", version, ids, err)
		}
	}
}

// Use equal iteration counts (-benchtime=1000x) for comparable table sizes.
// Measure index maintenance inside a transaction, excluding WAL checkpoints.
func BenchmarkInboxIndexWrites(b *testing.B) {
	goose.SetLogger(goose.NopLogger())
	b.Cleanup(func() { goose.SetLogger(log.Default()) })
	const message = `INSERT INTO inbox_questions(id,task_id,session_id,created_session_id,request_key,summary,context,question,options,status,created_at,updated_at,heartbeat_at)
		VALUES(?1,1,?1,?1,?1,'Summary','Context','Question','[]',`
	for _, tc := range []struct{ name, insert string }{
		{"Pending", message + `'pending',?2,?2,?2)`},
		{"Archived", message + `'answered',?2,?2,?2)`},
		{"CreateAndAnswer", message + `'pending',?2,?2,?2);
			UPDATE inbox_questions SET status='answered',answer='A',updated_at=?2 WHERE id=?1`},
		{"SessionWork", `INSERT INTO session_work(session_id,task_id,state,summary,evidence,uncertainty,observed_at,state_observed_at)
			VALUES(?1,1,'idle','Summary','','',?2,?2)`},
		{"Batch", `INSERT INTO notification_batches(id,status,created_at,updated_at) VALUES(?1,'completed',?2,?2)`},
		{"QueueAndComplete", `INSERT INTO notification_batches(id,status,created_at,updated_at) VALUES(?1,'queued',?2,?2);
			UPDATE notification_batches SET status='completed',updated_at=?2 WHERE id=?1`},
		{"Project", `INSERT INTO projects(name,repo_path,github_repo) VALUES(?1,?1,'org/repo-'||?2)`},
	} {
		for _, version := range []int64{75, 76} {
			b.Run(tc.name+"/v"+strconv.FormatInt(version, 10), func(b *testing.B) {
				db := inboxIndexDB(b, version)
				if _, err := db.Exec(`INSERT INTO projects(id,name,repo_path) VALUES(1,'Project','/p');
					INSERT INTO tasks(id,project_id,title,position) VALUES(1,1,'Task',0)`); err != nil {
					b.Fatal(err)
				}
				tx, err := db.Begin()
				if err != nil {
					b.Fatal(err)
				}
				defer tx.Rollback()
				i := 0
				for b.Loop() {
					i++
					if _, err := tx.Exec(tc.insert, strconv.Itoa(i), i); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
