package store

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestProjectsFromScratchMigration(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "projects.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	goose.SetBaseFS(migrationsFS)
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(db, "migrations", 66); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO projects(id,name,repo_path,managed) VALUES (1,'Local','/local',0),(2,'Clone','/clone',1)`,
		`INSERT INTO tasks(project_id,title,position,branch,worktree_path) VALUES
			(1,'Active',1,'task/active','/worktree'), (2,'Cleaned',1,NULL,NULL)`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	if err := goose.UpTo(db, "migrations", 67); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM tasks t JOIN projects p ON t.project_id = p.id
		WHERE p.from_scratch = 0 AND t.project_folder IS NULL AND t.working_dir IS t.worktree_path`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("existing task directories changed: %d %v", count, err)
	}
	if _, err := db.Exec(`UPDATE tasks SET project_folder='/local' WHERE title='Active'`); err == nil {
		t.Fatal("allowed a project folder to double as a removable worktree")
	}
	if _, err := db.Exec(`UPDATE projects SET from_scratch=1 WHERE managed=1`); err == nil {
		t.Fatal("allowed a project folder to be marked as a managed clone")
	}
	if err := goose.Down(db, "migrations"); err != nil {
		t.Fatal(err)
	}
	var path string
	if err := db.QueryRow(`SELECT worktree_path FROM tasks WHERE title='Active'`).Scan(&path); err != nil || path != "/worktree" {
		t.Fatalf("lost existing worktree on rollback: %q %v", path, err)
	}
}
