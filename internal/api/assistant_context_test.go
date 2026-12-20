package api

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAssistantContext(t *testing.T) {
	srv, db, f, home := contextServer(t)
	url := srv.URL + "/api/assistant/context"
	pid := createProject(t, srv, gitRepoWithCommit(t))
	project := f.Directory(pid)
	root := filepath.Dir(filepath.Dir(filepath.Dir(project)))
	workspace := filepath.Join(root, "workspaces", "1", "context")
	for scope, dir := range map[string]string{"global": home, "workspace": workspace, "project": project} {
		putGuidance(t, filepath.Join(dir, "memory.md"), scope)
		putGuidance(t, filepath.Join(dir, "skills", "demo", "SKILL.md"), "---\nname: demo\ndescription: "+scope+" demo\n---\n")
	}
	code, initial := doJSON(t, "GET", url, nil)
	if code != 200 || initial["use_defaults"] != true {
		t.Fatal(code, initial)
	}
	defaults := initial["selected"].([]any)
	if len(defaults) != 3 || !slices.Contains(defaults, any("global/memory")) ||
		!slices.Contains(defaults, any("global/skill/new-task")) || !slices.Contains(defaults, any("global/skill/find-project")) {
		t.Fatal(defaults)
	}
	ids := map[string]string{}
	for _, row := range initial["items"].([]any) {
		v := row.(map[string]any)
		ids[fmt.Sprint(v["scope"], "/", v["name"])] = v["id"].(string)
	}
	config := func(rev any, selected []string, text string, defaults bool, status int) map[string]any {
		t.Helper()
		code, out := doJSON(t, "PUT", url, map[string]any{
			"expected_revision": rev, "selected": selected, "instructions": text, "use_defaults": defaults,
		})
		if code != status {
			t.Fatal(code, out)
		}
		return out
	}
	rev := initial["revision"]
	for _, invalid := range [][]string{
		nil, {"global/skill/.."}, {"global/skill/gone"}, {"global/memory", "global/memory"},
		{ids["workspace/demo"], ids["project/demo"]},
	} {
		config(rev, invalid, "", false, 400)
	}
	config(rev, []string{}, strings.Repeat("x", 16385), false, 400)
	config(rev, []string{"global/memory"}, "", true, 400)
	selected := []string{ids["project/demo"], ids["workspace/memory.md"], ids["project/memory.md"]}
	saved := config(rev, selected, "Private guidance", false, 200)
	config(rev, []string{}, "", false, 409) // a stale editor on another tab
	if saved["use_defaults"] != false || len(saved["selected"].([]any)) != 3 {
		t.Fatal(saved)
	}
	prepare := func() string {
		t.Helper()
		dir, err := f.PrepareAssistant(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	dir := prepare()
	absent := func(rel string) {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
			t.Fatalf("unexpected %s (%v)", rel, err)
		}
	}
	readGuidance(t, filepath.Join(dir, "memory", "assistant.md"), "Private guidance")
	readGuidance(t, filepath.Join(dir, "memory", "workspace.md"), "workspace")
	readGuidance(t, filepath.Join(dir, "memory", "project.md"), "project")
	absent("memory/global.md")
	absent("skills/new-task")
	putGuidance(t, filepath.Join(project, "skills", "demo", "SKILL.md"), "edited")
	readGuidance(t, filepath.Join(dir, "skills", "demo", "SKILL.md"), "edited")
	// A replacement owner with the same numeric ID must not inherit access.
	if _, err := db.Exec("UPDATE project_context_owners SET generation=lower(hex(randomblob(16))) WHERE owner_id=?", pid); err != nil {
		t.Fatal(err)
	}
	prepare()
	absent("memory/project.md")
	absent("skills/demo")
	code, unavailable := doJSON(t, "GET", url, nil)
	if code != 200 || len(unavailable["unavailable"].([]any)) != 2 {
		t.Fatal(code, unavailable)
	}
	empty := config(unavailable["revision"], []string{}, "", false, 200)
	// Saving does not rewire a running assistant's files.
	readGuidance(t, filepath.Join(dir, "memory", "assistant.md"), "Private guidance")
	prepare()
	absent("memory/assistant.md")
	absent("memory/workspace.md")
	absent("skills/new-task")
	config(empty["revision"], []string{}, "", true, 200)
	prepare()
	readGuidance(t, filepath.Join(dir, "memory", "global.md"), "global")
	if _, err := os.Stat(filepath.Join(dir, "skills", "new-task", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}
