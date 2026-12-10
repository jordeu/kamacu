package projectcontext

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"kamacu/internal/store"
)

func TestInterruptedArchivesAndInstancePaths(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "kamacu.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE projects (id INTEGER PRIMARY KEY, repo_path TEXT, created_at TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO projects VALUES(12, '/repo', 'original')"); err != nil {
		t.Fatal(err)
	}
	f, err := New(home, path)
	if err != nil {
		t.Fatal(err)
	}
	if f.Directory(12) != filepath.Join(home, "projects", "12", "context") {
		t.Fatal(f.Directory(12))
	}
	file := filepath.Join(f.Directory(12), "instructions.md")
	if err := os.MkdirAll(f.Directory(12), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.stageArchive(12, identity("/repo", "original")); err != nil {
		t.Fatal(err)
	}
	if err := f.Recover(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "preserve" {
		t.Fatal("restore", err)
	}
	if _, err := f.stageArchive(12, identity("/repo", "original")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE projects SET created_at='recreated' WHERE id=12"); err != nil {
		t.Fatal(err)
	}
	if err := f.Recover(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("context inherited by reused id", err)
	}
	archives, err := filepath.Glob(filepath.Join(home, "archive", "projects", "12", "*", "context", "instructions.md"))
	if err != nil || len(archives) != 1 {
		t.Fatal(archives, err)
	}
	if got, err := os.ReadFile(archives[0]); err != nil || string(got) != "preserve" {
		t.Fatal("archive", err)
	}
	// Recovery keeps a user's newly recreated folder and archives the interrupted copy.
	if err := os.MkdirAll(f.Directory(12), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("before interruption"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.stageArchive(12, identity("/repo", "recreated")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.Directory(12), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("user replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.Recover(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "user replacement" {
		t.Fatal("overwrote replacement", err)
	}
	archives, err = filepath.Glob(filepath.Join(home, "archive", "projects", "12", "*", "context", "instructions.md"))
	if err != nil || len(archives) != 2 {
		t.Fatal(archives, err)
	}
	custom := filepath.Join(home, "custom.db")
	if err := os.WriteFile(custom, nil, 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(custom, alias); err != nil {
		t.Fatal(err)
	}
	other, err := New(home, custom)
	if err != nil {
		t.Fatal(err)
	}
	linked, err := New(home, alias)
	if err != nil || linked.Directory(12) != other.Directory(12) || other.Directory(12) == f.Directory(12) {
		t.Fatal(other, linked, err)
	}
}

func TestWorkspaceArchiveRecovery(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home [custom]")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "kamacu.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO workspaces(id,name) VALUES(2,'old')"); err != nil {
		t.Fatal(err)
	}
	f, err := New(home, path)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	s, err := f.owner(t.Context(), tx, "workspace", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	live := f.scopeDir("workspace", 2)
	s.Kind = "memory"
	if err := os.WriteFile(filepath.Join(live, "memory.md"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(home, "archive", "workspaces", "2", s.Generation, "context")
	if err := os.MkdirAll(filepath.Dir(archive), 0700); err != nil {
		t.Fatal(err)
	}
	// Crash after staging the files and switching the alias, before SQLite commits.
	if err := os.Rename(live, archive); err != nil {
		t.Fatal(err)
	}
	if err := replaceLink(archive, f.ownerLink(s)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := f.Recover(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(f.target(s)); err != nil || string(data) != "original" {
		t.Fatal(string(data), err)
	}
	if _, err := os.Stat(archive); !os.IsNotExist(err) {
		t.Fatal(archive, err)
	}
	// Include an absolute link to an internal file and a relative link to an external one.
	external := filepath.Join(home, "shared.md")
	if err := os.WriteFile(external, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(live, external)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, filepath.Join(live, "external.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(live, "memory.md"), filepath.Join(live, "internal.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DeleteWorkspace(t.Context(), db, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO workspaces(id,name) VALUES(2,'new')"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(live, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(live, "memory.md"), []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.Recover(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(f.target(s)); err != nil || string(data) != "original" {
		t.Fatal(string(data), err)
	}
	for name, want := range map[string]string{"external.md": "external", "internal.md": "original"} {
		got, err := os.ReadFile(filepath.Join(archive, name))
		if err != nil || string(got) != want {
			t.Fatal(name, string(got), err)
		}
	}

}

func TestTaskFoldersIsolatedAcrossDatabases(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "memory.md"), []byte("global"), 0600); err != nil {
		t.Fatal(err)
	}
	var folders []string
	for _, name := range []string{"kamacu.db", "custom.db"} {
		path := filepath.Join(home, name)
		db, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := store.Migrate(db); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO projects(id,name,repo_path) VALUES(1,'p','/p'); INSERT INTO tasks(id,project_id,title,position) VALUES(1,1,'t',1)"); err != nil {
			t.Fatal(err)
		}
		f, err := New(home, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.PrepareExisting(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		for _, scope := range []string{"workspace", "project"} {
			if err := os.WriteFile(filepath.Join(f.scopeDir(scope, 1), "memory.md"), []byte(name), 0600); err != nil {
				t.Fatal(err)
			}
		}
		dir, err := f.PrepareTask(t.Context(), db, 1)
		if err != nil {
			t.Fatal(err)
		}
		folders = append(folders, dir)
	}
	for i, dir := range folders {
		for _, scope := range []string{"global", "workspace", "project"} {
			want := []string{"kamacu.db", "custom.db"}[i]
			if scope == "global" {
				want = "global"
			}
			got, err := os.ReadFile(filepath.Join(dir, "memory", scope+".md"))
			if err != nil || string(got) != want {
				t.Fatal(dir, scope, string(got), err)
			}
		}
	}
}

func TestWorkspaceRecoveryPreservesRecreatedContext(t *testing.T) {
	home := t.TempDir()
	dbPath := filepath.Join(home, "kamacu.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO workspaces(id,name) VALUES(2,'workspace')"); err != nil {
		t.Fatal(err)
	}
	f, err := New(home, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var generation string
	if err := db.QueryRow("SELECT generation FROM workspace_context_owners WHERE owner_id=2").Scan(&generation); err != nil {
		t.Fatal(err)
	}
	owner := Source{Scope: "workspace", Owner: 2, Generation: generation}
	live, archive := f.scopeDir("workspace", 2), f.workspaceArchive(owner)
	for file, contents := range map[string]string{live: "recreated", archive: "staged"} {
		if err := os.MkdirAll(file, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(file, "memory.md"), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := f.Recover(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := filepath.Glob(filepath.Dir(archive) + ".recovered-*/context/memory.md")
	if err != nil || len(saved) != 1 {
		t.Fatal(saved, err)
	}
	for file, want := range map[string]string{saved[0]: "staged", filepath.Join(live, "memory.md"): "recreated"} {
		got, err := os.ReadFile(file)
		if err != nil || string(got) != want {
			t.Fatal(file, string(got), err)
		}
	}
	if _, err := f.DeleteWorkspace(t.Context(), db, 2); err != nil {
		t.Fatal(err)
	}
}
