package store

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestDynamicContextMigrationPreservesSelections(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "existing.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", 69); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO projects(id,name,repo_path) VALUES (10,'legacy','/legacy')`); err != nil {
		t.Fatal(err)
	}
	const selected = `[{"scope":"global","owner":0,"kind":"skill","name":"new-task"}]`
	for i, selection := range []string{"[]", selected, selected} {
		_, err := db.Exec(`INSERT INTO tasks(project_id,title,status,position,recurrent,context_selection,context_key,context_uses_defaults)
			VALUES (10,'series','todo',?,1,?,lower(hex(randomblob(16))),?)`, i, selection, i == 2)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`CREATE TEMP TABLE before_context AS SELECT id,context_key,context_selection,context_uses_defaults FROM tasks`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Migrate(db); err != nil {
			t.Fatal(err)
		}
		var n int
		err := db.QueryRow(`SELECT COUNT(*) FROM tasks t JOIN before_context b ON b.id=t.id
			WHERE b.context_key=t.context_key AND b.context_selection=t.context_selection
				AND b.context_uses_defaults=t.context_uses_defaults AND t.recurrent
				AND t.context_decision IS NULL AND t.context_template IS NULL`).Scan(&n)
		if err != nil || n != 3 {
			t.Fatalf("preserved %d existing series: %v", n, err)
		}
	}
}
