package projectcontext

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"kamacu/internal/store"
)

func TestBootSeedsDefaultsWithoutProjectsAndPreservesEdits(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "kamacu.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	f, err := New(home, path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := f.PrepareExisting(ctx, db); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"find-project", "new-task"} {
		dir := filepath.Join(home, "skills", name)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("shared skill directory %s: %v, %v", name, info, err)
		}
		file := filepath.Join(dir, "SKILL.md")
		info, err = os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("installed skill %s: %v, %v", name, info, err)
		}
		want, err := defaultSkills.ReadFile("defaults/" + name + "/SKILL.md")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != string(want) {
			t.Fatalf("incomplete installed skill %s: %v", name, err)
		}
	}

	edited := filepath.Join(home, "skills", "find-project", "SKILL.md")
	if err := os.WriteFile(edited, []byte("local instructions"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, "skills", "new-task", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO projects(id,name,repo_path) VALUES(1,'demo','/demo')"); err != nil {
		t.Fatal(err)
	}
	if err := f.PrepareExisting(ctx, db); err != nil {
		t.Fatal(err)
	}
	skills := filepath.Join(home, "skills")
	if got, err := os.ReadFile(filepath.Join(skills, "find-project", "SKILL.md")); err != nil || string(got) != "local instructions" {
		t.Fatalf("project lost shared edits: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(skills, "new-task", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}

func TestBootMigratesDirectorLinksAndPreservesOtherSources(t *testing.T) {
	root := t.TempDir()
	f := &Folders{root: root, sharedSkills: filepath.Join(root, "skills")}
	if err := os.Mkdir(f.sharedSkills, 0700); err != nil {
		t.Fatal(err)
	}
	director := filepath.Join(root, "other checkout", "kamacu-director", ".claude", "skills")
	source := filepath.Join(director, "find-project", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("director copy"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"find-project", "new-task"} {
		target, err := filepath.Rel(f.sharedSkills, filepath.Join(director, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(f.sharedSkills, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.seedDefaultSkills(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"find-project", "new-task"} {
		dir := filepath.Join(f.sharedSkills, name)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("%s still depends on director: %v, %v", dir, info, err)
		}
		want, err := defaultSkills.ReadFile("defaults/" + name + "/SKILL.md")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "SKILL.md")); err != nil || string(got) != string(want) {
			t.Fatal(name, err)
		}
	}
	if got, err := os.ReadFile(source); err != nil || string(got) != "director copy" {
		t.Fatal("director file changed", err)
	}

	// A deliberately linked custom version of a built-in still takes precedence.
	dir := filepath.Join(f.sharedSkills, "find-project")
	custom := filepath.Join(root, "custom")
	if err := os.Rename(dir, custom); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(custom, dir); err != nil {
		t.Fatal(err)
	}
	if err := f.seedDefaultSkills(); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(dir); err != nil || target != custom {
		t.Fatalf("lost custom skill link: %q, %v", target, err)
	}
}

func TestLegacyProjectCatalogAndBackfill(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "kamacu.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO projects(id,name,repo_path) VALUES(1,'p','/p'),(2,'both','/both');INSERT INTO tasks(project_id,title,position) VALUES(1,'legacy',1)"); err != nil {
		t.Fatal(err)
	}
	f, err := New(home, path)
	if err != nil {
		t.Fatal(err)
	}
	put := func(path, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	project := f.Directory(1)
	put(filepath.Join(project, "instructions.md"), "standing instructions")
	// Model interruption between publishing memory and replacing the old name.
	if err := os.Link(filepath.Join(project, "instructions.md"), filepath.Join(project, ".kamacu-migrating-instructions")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(project, "instructions.md"), filepath.Join(project, "memory.md")); err != nil {
		t.Fatal(err)
	}
	put(filepath.Join(f.Directory(2), "instructions.md"), "old")
	put(filepath.Join(f.Directory(2), "memory.md"), "new")
	put(filepath.Join(project, "skills", "local", "SKILL.md"), "authored")
	custom := t.TempDir()
	put(filepath.Join(custom, "SKILL.md"), "custom")
	if err := os.Symlink(custom, filepath.Join(project, "skills", "linked")); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(home, "skills", "common")
	put(filepath.Join(global, "SKILL.md"), "shared")
	if err := os.Symlink(global, filepath.Join(project, "skills", "common")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := f.PrepareExisting(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		if err := f.Backfill(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		put(filepath.Join(project, "skills", "later", "SKILL.md"), "future")
	}
	dir, err := f.PrepareTask(t.Context(), db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "skills", "later")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for file, want := range map[string]string{filepath.Join(dir, "skills", "local", "SKILL.md"): "authored", filepath.Join(dir, "skills", "linked", "SKILL.md"): "custom", filepath.Join(dir, "memory", "project.md"): "standing instructions", filepath.Join(project, "instructions.md"): "standing instructions", filepath.Join(f.Directory(2), "instructions.md"): "old", filepath.Join(f.Directory(2), "memory.md"): "new"} {
		if got, err := os.ReadFile(file); err != nil || string(got) != want {
			t.Fatal(file, string(got), err)
		}
	}
	if target, err := os.Readlink(filepath.Join(dir, "skills", "common")); err != nil || target != global {
		t.Fatal(target, err)
	}
	if target, err := os.Readlink(filepath.Join(project, "skills", "common")); err != nil || target != global {
		t.Fatal(target, err)
	}
}

func TestBundledNewTaskUpgradePreservesCustomizations(t *testing.T) {
	home := t.TempDir()
	f := &Folders{root: home, sharedSkills: filepath.Join(home, "skills")}
	dir := filepath.Join(f.sharedSkills, "new-task")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	next, err := defaultSkills.ReadFile("defaults/new-task/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "SKILL.md")
	for _, version := range []string{"v1", "v2", "v3", "v4", "v5", "v6"} {
		t.Run(version, func(t *testing.T) {
			previous, err := os.ReadFile("testdata/new-task-" + version + ".md")
			if err != nil {
				t.Fatal(err)
			}
			custom := string(previous) + "\nCustom workflow"
			for _, test := range []struct{ initial, want string }{
				{string(previous), string(next)},
				{custom, custom},
			} {
				if err := os.WriteFile(file, []byte(test.initial), 0600); err != nil {
					t.Fatal(err)
				}
				if err := f.seedDefaultSkills(); err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(file); err != nil || string(got) != test.want {
					t.Fatal("unexpected installed skill", err)
				}
			}
		})
	}
}
