package projectcontext

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClaudePlugin(t *testing.T) {
	dir := t.TempDir()
	add := func(name, content string) {
		t.Helper()
		source := t.TempDir()
		if err := os.WriteFile(filepath.Join(source, "SKILL.md"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(source, filepath.Join(dir, "skills", name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, part := range []string{"skills", "hooks", "memory"} {
		if err := os.Mkdir(filepath.Join(dir, part), 0700); err != nil {
			t.Fatal(err)
		}
	}
	add("legacy", "First body line")
	add("blank", "---\ndescription: ' '\n---\nBody")
	add("broken", "---\ndescription: unfinished\n")
	add("invalid", "---\ndescription: invalid\nx: [\n---\nBody")
	if path, cleanup, err := ClaudePlugin(dir); err != nil || path != "" || cleanup != nil {
		t.Fatalf("unexpected plugin %q, err %v", path, err)
	}
	add("selected", "---\ndescription: |\n  A real description\n---\nBody")
	path, cleanup, err := ClaudePlugin(dir)
	if err != nil || path == "" {
		t.Fatalf("missing plugin: %v", err)
	}
	defer cleanup()
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) != 1 || entries[0].Name() != "skills" {
		t.Fatalf("plugin root %v, err %v", entries, err)
	}
	entries, err = os.ReadDir(filepath.Join(path, "skills"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "selected" {
		t.Fatalf("plugin skills %v, err %v", entries, err)
	}
	cleanup()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("plugin still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "skills", "selected", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}
