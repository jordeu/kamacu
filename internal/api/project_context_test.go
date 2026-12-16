package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kamacu/internal/projectcontext"
	"kamacu/internal/session"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
)

func TestProjectContextOnStartAndResume(t *testing.T) {
	srv, mgr, db, transcripts, record := newResumeServer(t)
	id, _ := worktreeTask(t, srv, "Live project instructions")
	var projectID int64
	if err := db.QueryRow("SELECT project_id FROM tasks WHERE id=?", id).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	var dbPath string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(&dbPath); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(t.TempDir(), "kamacu home")
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	folders, err := projectcontext.New(base, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := folders.PrepareExisting(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	memory := filepath.Join(folders.Directory(projectID), "memory.md")
	if err := os.WriteFile(memory, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(base, "skills", "selected", "SKILL.md")
	putGuidance(t, skill, "global skill")
	globalMemory := filepath.Join(base, "memory.md")
	putGuidance(t, globalMemory, "global memory")
	dir, err := folders.PrepareTask(t.Context(), db, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Dir(skill)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(globalMemory); err != nil {
		t.Fatal(err)
	}
	putGuidance(t, filepath.Join(folders.Directory(projectID), "skills", "selected", "SKILL.md"), "project skill")
	stub := filepath.Join(base, "test-agent")
	const script = `#!/bin/sh
set -eu
test "$3" = --plugin-dir
test "$(basename "$4")" = context
test ! -e "$4/memory"
if test -e "$KAMACU_PROJECT_CONTEXT/skills/selected/SKILL.md"; then
	test ! -e "$4/skills/selected"
fi
for skill in find-project new-task; do
	test -s "$KAMACU_PROJECT_CONTEXT/skills/$skill/SKILL.md"
	test "$4/skills/$skill/SKILL.md" -ef "$KAMACU_PROJECT_CONTEXT/skills/$skill/SKILL.md"
done
cat "$KAMACU_PROJECT_CONTEXT/memory/project.md" > "$FAKE_CLAUDE_ARGS_FILE"
exec sleep 60
`
	if err := os.WriteFile(stub, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: stub, ProjectContext: func(id int64, engine string) (string, error) {
		if engine != "claude" {
			return "", fmt.Errorf("unexpected engine %s", engine)
		}
		return folders.PrepareTask(t.Context(), db, id)
	}})
	t.Setenv("KAMACU_PROJECT_CONTEXT", "wrong inherited directory")
	launch := func(resume bool, want string) sql.NullString {
		t.Helper()
		// Exercise per-launch provisioning, including a link removed between sessions.
		if err := os.Remove(filepath.Join(dir, "skills", "find-project")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(memory, []byte(want), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(record, nil, 0600); err != nil {
			t.Fatal(err)
		}
		status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent", "resume": resume})
		if status != 201 {
			t.Fatal(status, body)
		}
		if got := readArgv(t, record); len(got) != 1 || got[0] != want {
			t.Fatalf("read %q, want %s", got, want)
		}
		var warning sql.NullString
		if err := db.QueryRow("SELECT context_error FROM tasks WHERE id=?", id).Scan(&warning); err != nil {
			t.Fatal(err)
		}
		mgr.StopAllForTask(id)
		seedTranscript(t, transcripts, claudeSessionIDFor(t, db, id).String)
		return warning
	}

	skillLink := filepath.Join(dir, "skills", "selected")
	memoryLink := filepath.Join(dir, "memory", "global.md")
	skillWarning := fmt.Sprintf("unavailable global 0 skill %q at %s", "selected", skill)
	memoryWarning := fmt.Sprintf("unavailable global 0 memory %q at %s", "memory.md", globalMemory)
	if got := launch(false, "original"); got.String != memoryWarning+"\n"+skillWarning {
		t.Fatalf("Start reported %q, want both missing sources", got.String)
	}
	for _, path := range []string{skillLink, memoryLink} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("missing source still linked at %s: %v", path, err)
		}
	}

	putGuidance(t, globalMemory, "restored global memory")
	if got := launch(true, "edited"); got.String != skillWarning {
		t.Fatalf("Resume reported %q, want %q", got.String, skillWarning)
	}
	readGuidance(t, memoryLink, "restored global memory")
	if _, err := os.Lstat(skillLink); !os.IsNotExist(err) {
		t.Fatalf("missing skill still linked on Resume: %v", err)
	}

	putGuidance(t, skill, "restored global skill")
	if got := launch(true, "edited again"); got.Valid {
		t.Fatalf("warning after restore: %q", got.String)
	}
	readGuidance(t, filepath.Join(skillLink, "SKILL.md"), "restored global skill")
}

func TestProjectDeletionArchivesContextBeforeIDReuse(t *testing.T) {
	_, db, dbPath := newTestServer(t)
	root := t.TempDir()
	folders, err := projectcontext.New(root, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	RoutesWithProjectContext(mux, db, worktree.NewService(t.TempDir()), session.NewManager(), tmux.Client{}, folders)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	repo := gitRepo(t)
	// A blocked library must not register a project that the client saw fail.
	library := filepath.Join(root, "skills")
	if err := os.WriteFile(library, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if status, body := doJSON(t, "POST", srv.URL+"/api/projects", map[string]any{"repo_path": repo}); status != 500 {
		t.Fatal(status, body)
	}
	if err := os.Remove(library); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(library, "shared", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(source), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("shared"), 0600); err != nil {
		t.Fatal(err)
	}
	id := createProject(t, srv, repo)
	dir := folders.Directory(id)
	if err := os.Symlink(filepath.Dir(source), filepath.Join(dir, "skills", "shared")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "instructions.md"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	// A failed archive must leave the project addressable and its files usable.
	instance := filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	archiveRoot := filepath.Join(instance, "archive")
	if err := os.WriteFile(archiveRoot, []byte("blocked archive directory"), 0600); err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("%s/api/projects/%d", srv.URL, id)
	if status, _ := doJSON(t, "DELETE", url, nil); status != 500 {
		t.Fatal(status)
	}
	if status, _ := doJSON(t, "GET", url, nil); status != 200 {
		t.Fatal(status)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "instructions.md")); err != nil || string(got) != "original" {
		t.Fatal(string(got), err)
	}
	if err := os.Remove(archiveRoot); err != nil {
		t.Fatal(err)
	}
	// Failure after staging must restore the folder before the request returns.
	if _, err := db.Exec("CREATE TRIGGER reject_delete BEFORE DELETE ON projects BEGIN SELECT RAISE(ABORT,'test failure'); END"); err != nil {
		t.Fatal(err)
	}
	if status, _ := doJSON(t, "DELETE", url, nil); status != 500 {
		t.Fatal(status)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "instructions.md")); err != nil || string(got) != "original" {
		t.Fatalf("rollback lost instructions: %q %v", got, err)
	}
	if _, err := db.Exec("DROP TRIGGER reject_delete"); err != nil {
		t.Fatal(err)
	}
	status, body := doJSON(t, "DELETE", url, nil)
	if status != 204 {
		t.Fatal(status, body)
	}
	if next := createProject(t, srv, repo); next != id {
		t.Fatalf("expected reuse, got %d", next)
	}
	if _, err := os.Stat(filepath.Join(dir, "instructions.md")); !os.IsNotExist(err) {
		t.Fatal("inherited context", err)
	}
	archives, err := filepath.Glob(filepath.Join(root, "instances", "*", "archive", "projects", fmt.Sprint(id), "*", "context", "instructions.md"))
	if err != nil || len(archives) != 1 {
		t.Fatal(archives, err)
	}
	for _, contextDir := range []string{filepath.Dir(archives[0])} {
		link := filepath.Join(contextDir, "skills", "shared")
		if got, err := os.Readlink(link); err != nil || got != filepath.Dir(source) {
			t.Fatalf("skill link %s = %q, %v", link, got, err)
		}
	}
}

func TestArchiveFailurePreservesManagedWorktreeAndAgent(t *testing.T) {
	_, db, dbPath := newTestServer(t)
	root := t.TempDir()
	folders, err := projectcontext.New(root, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	mgr := session.NewManager()
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: testdataFakeClaude(t), ProjectContext: func(id int64, engine string) (string, error) { return folders.PrepareTask(t.Context(), db, id) }})
	mux := http.NewServeMux()
	RoutesWithProjectContext(mux, db, worktree.NewService(t.TempDir()), mgr, tmux.Client{}, folders)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	id, _, clone := makeManagedProject(t, db)
	task, wt := addManagedTaskWorktree(t, srv, id, "preserve on archive error")
	agent, err := mgr.Spawn(session.SpawnOpts{Kind: session.KindAgent, ProjectID: id, TaskID: task, Cwd: wt, AgentEngine: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Stop()
	dir := folders.Directory(id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	archiveRoot := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(dir))), "archive")
	if err := os.WriteFile(archiveRoot, nil, 0600); err != nil {
		t.Fatal(err)
	}
	status, body := doJSON(t, "DELETE", fmt.Sprintf("%s/api/projects/%d", srv.URL, id), map[string]bool{"force": true})
	if status != 500 {
		t.Fatalf("status=%d body=%v", status, body)
	}
	for _, p := range []string{wt, clone, dir} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(p, err)
		}
	}
	if agent.Info().Status != session.StatusRunning {
		t.Fatal("agent stopped before archiving")
	}
}

func contextServer(t *testing.T) (*httptest.Server, *sql.DB, *projectcontext.Folders, string) {
	t.Helper()
	_, db, path := newTestServer(t)
	home := t.TempDir()
	folders, err := projectcontext.New(home, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := folders.PrepareExisting(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	RoutesWithProjectContext(mux, db, worktree.NewService(t.TempDir()), session.NewManager(), tmux.Client{}, folders)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, db, folders, home
}
func putGuidance(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}
func readGuidance(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s: got %q (%v), want %q", path, got, err, want)
	}
}
func taskFolder(t *testing.T, db *sql.DB, f *projectcontext.Folders, id int64) string {
	t.Helper()
	var key string
	if err := db.QueryRow("SELECT context_key FROM tasks WHERE id=?", id).Scan(&key); err != nil {
		t.Fatal(err)
	}
	instance := filepath.Dir(filepath.Dir(filepath.Dir(f.Directory(1))))
	return filepath.Join(instance, "tasks", fmt.Sprint(id), key, "context")
}

func TestContextSelectionTransferArchiveAndRecurrence(t *testing.T) {
	srv, db, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	workspaceCreate := func(name string) {
		t.Helper()
		code, body := doJSON(t, "POST", srv.URL+"/api/workspaces", map[string]string{"name": name})
		if code != 201 || body["id"] != float64(2) {
			t.Fatal(code, body)
		}
	}
	workspaceCreate("Original")
	if code, body := doJSON(t, "PATCH", fmt.Sprintf("%s/api/projects/%d", srv.URL, pid), map[string]any{"workspace_id": 2}); code != 200 {
		t.Fatal(code, body)
	}
	project := f.Directory(pid)
	root := filepath.Dir(filepath.Dir(filepath.Dir(project)))
	workspace := filepath.Join(root, "workspaces", "2", "context")
	skill := func(scope string) string { return "---\nname: review\ndescription: " + scope + " review\n---\n" }
	for scope, path := range map[string]string{"project": project, "workspace": workspace, "global": home} {
		putGuidance(t, filepath.Join(path, "skills", "review", "SKILL.md"), skill(scope))
		putGuidance(t, filepath.Join(path, "memory.md"), "# "+scope)
	}
	base := fmt.Sprintf("%s/api/projects/%d", srv.URL, pid)
	status, entries := doJSONList(t, base+"/context")
	if status != 200 {
		t.Fatal(status)
	}
	ids := map[string]string{}
	for _, e := range entries {
		scope := e["scope"].(string)
		if e["kind"] == "skill" && e["name"] == "review" {
			if e["default"] != (scope == "project") || e["description"] != scope+" review" {
				t.Fatal(e)
			}
			ids[scope] = e["id"].(string)
		} else if e["kind"] == "memory" {
			if e["description"] != scope {
				t.Fatal(e)
			}
			ids[scope+" memory"] = e["id"].(string)
		}
	}
	if len(ids) != 6 {
		t.Fatal(ids)
	}
	create := func(title string, context []string, want int) int64 {
		t.Helper()
		req := map[string]any{"title": title}
		if context != nil {
			req["context"] = context
		}
		code, body := doJSON(t, "POST", base+"/tasks", req)
		if code != want || body["context_error"] != nil {
			t.Fatal(code, body)
		}
		if code != 201 {
			return 0
		}
		return taskID(t, body)
	}
	create("conflict", []string{ids["workspace"], ids["global"]}, 400)
	create("unknown", []string{"bogus"}, 400)
	other := createProject(t, srv, gitRepoWithCommit(t))
	otherBase := fmt.Sprintf("%s/api/projects/%d/tasks", srv.URL, other)
	if code, body := doJSON(t, "POST", otherBase, map[string]any{"title": "foreign", "context": []string{ids["project"]}}); code != 400 {
		t.Fatal(code, body)
	}
	taskCount(t, db, other, 0)
	taskCount(t, db, pid, 0)
	defaults := create("default", nil, 201)
	dir := taskFolder(t, db, f, defaults)
	readGuidance(t, filepath.Join(dir, "skills", "review", "SKILL.md"), skill("project"))
	for _, scope := range []string{"global", "workspace", "project"} {
		readGuidance(t, filepath.Join(dir, "memory", scope+".md"), "# "+scope)
	}
	override := create("override", []string{ids["global"], ids["workspace memory"]}, 201)
	overrideDir := taskFolder(t, db, f, override)
	readGuidance(t, filepath.Join(overrideDir, "skills", "review", "SKILL.md"), skill("global"))
	empty := create("empty", []string{}, 201)
	emptyDir := taskFolder(t, db, f, empty)
	for _, part := range []string{"skills", "memory"} {
		entries, err := os.ReadDir(filepath.Join(emptyDir, part))
		if err != nil || len(entries) != 0 {
			t.Fatal(entries, err)
		}
	}
	if code, body := doJSON(t, "PATCH", base, map[string]any{"workspace_id": 1}); code != 200 {
		t.Fatal(code, body)
	}
	create("stale", []string{ids["workspace"]}, 400)
	if code, body := doJSON(t, "DELETE", srv.URL+"/api/workspaces/2", nil); code != 204 {
		t.Fatal(code, body)
	}
	workspaceCreate("Replacement")
	putGuidance(t, filepath.Join(workspace, "memory.md"), "replacement data")
	readGuidance(t, filepath.Join(overrideDir, "memory", "workspace.md"), "# workspace")
	contextURL := fmt.Sprintf("%s/api/tasks/%d/context", srv.URL, override)
	code, view := doJSON(t, "GET", contextURL, nil)
	selected, ok := view["entries"].([]any)
	if code != 200 || !ok || len(selected) != 2 {
		t.Fatal(code, view)
	}
	review := selected[0].(map[string]any)
	if review["scope"] != "global" || review["description"] != "global review" || review["available"] != true || review["path"] != "skills/review/SKILL.md" {
		t.Fatal(review)
	}
	workspaceURL := contextURL + "/" + selected[1].(map[string]any)["id"].(string)
	if code, preview := doJSON(t, "GET", workspaceURL, nil); code != 200 || preview["text"] != "# workspace" {
		t.Fatal(code, preview)
	}
	if code, emptyView := doJSON(t, "GET", fmt.Sprintf("%s/api/tasks/%d/context", srv.URL, empty), nil); code != 200 || len(emptyView["entries"].([]any)) != 0 {
		t.Fatal(code, emptyView)
	}
	workspaceTarget, err := os.Readlink(filepath.Join(overrideDir, "memory", "workspace.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(workspaceTarget)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(workspace, filepath.Dir(workspaceTarget)); err != nil {
		t.Fatal(err)
	}
	if code, preview := doJSON(t, "GET", workspaceURL, nil); code != 404 {
		t.Fatal(code, preview)
	}
	if _, err := f.PrepareTask(t.Context(), db, override); err != nil {
		t.Fatal(err)
	}
	readGuidance(t, filepath.Join(overrideDir, "memory", "workspace.md"), "# workspace")
	newer := create("after transfer", nil, 201)
	if _, err := os.Lstat(filepath.Join(taskFolder(t, db, f, newer), "memory", "workspace.md")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	setRecurrent(t, srv, override, true)
	recurrentMove(t, srv, override, "done")
	var successor int64
	if err := db.QueryRow("SELECT max(id) FROM tasks").Scan(&successor); err != nil {
		t.Fatal(err)
	}
	nextDir := taskFolder(t, db, f, successor)
	readGuidance(t, filepath.Join(nextDir, "memory", "workspace.md"), "# workspace")
	readGuidance(t, filepath.Join(nextDir, "skills", "review", "SKILL.md"), skill("global"))
	if code, body := doJSON(t, "DELETE", fmt.Sprintf("%s/api/tasks/%d", srv.URL, successor), nil); code != 204 {
		t.Fatal(code, body)
	}
	if _, err := os.Stat(nextDir); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if reused := create("replacement", []string{}, 201); reused != successor || taskFolder(t, db, f, reused) == nextDir {
		t.Fatal(reused, nextDir)
	}
	if code, body := doJSON(t, "DELETE", base, nil); code != 204 {
		t.Fatal(code, body)
	}
	for _, gone := range []string{dir, overrideDir, emptyDir} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatal(gone, err)
		}
	}
	readGuidance(t, filepath.Join(home, "skills", "review", "SKILL.md"), skill("global"))
}

func TestContextProvisionRetryAndMissingSource(t *testing.T) {
	srv, db, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	root := filepath.Dir(filepath.Dir(filepath.Dir(f.Directory(pid))))
	blocked := filepath.Join(root, "tasks")
	putGuidance(t, blocked, "obstruction")
	memory := filepath.Join(home, "memory.md")
	putGuidance(t, memory, "original")
	task := createTask(t, srv, pid, "retry context")
	id := taskID(t, task)
	if task["context_error"] == nil {
		t.Fatal(task)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	dir, err := f.PrepareTask(t.Context(), db, id)
	if err != nil {
		t.Fatal(err)
	}
	readGuidance(t, filepath.Join(dir, "memory", "global.md"), "original")
	if err := os.Remove(memory); err != nil {
		t.Fatal(err)
	}
	_, warning, err := f.PrepareTaskWithWarning(t.Context(), db, id)
	if err != nil || warning == nil || !strings.Contains(*warning, "global 0 memory") {
		t.Fatal(warning, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "memory", "global.md")); !os.IsNotExist(err) {
		t.Fatalf("missing memory still linked: %v", err)
	}
	putGuidance(t, memory, "restored")
	putGuidance(t, filepath.Join(home, "skills", "late", "SKILL.md"), "late")
	if err := f.Backfill(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var message sql.NullString
	if err := db.QueryRow("SELECT context_error FROM tasks WHERE id=?", id).Scan(&message); err != nil || message.Valid {
		t.Fatal(message, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "skills", "late")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	readGuidance(t, filepath.Join(dir, "memory", "global.md"), "restored")
	taskCount(t, db, pid, 1)
}

func TestMissingSourceDoesNotMaskProvisioningFailure(t *testing.T) {
	srv, db, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	memory := filepath.Join(home, "memory.md")
	putGuidance(t, memory, "original")
	id := taskID(t, createTask(t, srv, pid, "context failures"))
	if err := os.Remove(memory); err != nil {
		t.Fatal(err)
	}
	requireFailure := func(want string) {
		t.Helper()
		dir, err := f.PrepareTask(t.Context(), db, id)
		if dir != "" || err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("PrepareTask returned (%q, %v), want failure containing %q", dir, err, want)
		}
	}

	// Fail link repair after the missing memory has already been detected.
	obstruction := filepath.Join(taskFolder(t, db, f, id), "skills", "obstruction", "child")
	putGuidance(t, obstruction, "keep")
	requireFailure("obstruction")
	if err := os.RemoveAll(filepath.Dir(obstruction)); err != nil {
		t.Fatal(err)
	}

	if _, err := db.Exec("CREATE TRIGGER reject_warning BEFORE UPDATE OF context_error ON tasks BEGIN SELECT RAISE(ABORT,'write failed'); END"); err != nil {
		t.Fatal(err)
	}
	requireFailure("write failed")
	if _, err := db.Exec("DROP TRIGGER reject_warning"); err != nil {
		t.Fatal(err)
	}

	// A malformed owner generation cannot identify an archived workspace.
	selection := `[{"scope":"workspace","owner":1,"generation":"invalid","kind":"memory","name":"memory.md"}]`
	if _, err := db.Exec("UPDATE tasks SET context_selection=? WHERE id=?", selection, id); err != nil {
		t.Fatal(err)
	}
	requireFailure("invalid workspace context generation")
	// A corrupt live owner row must not redirect a valid selection to the archive.
	if _, err := db.Exec(`UPDATE tasks SET context_selection=json_set(context_selection, '$[0].generation',
		(SELECT generation FROM workspace_context_owners WHERE owner_id=1)) WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE workspace_context_owners SET generation='invalid' WHERE owner_id=1"); err != nil {
		t.Fatal(err)
	}
	requireFailure("invalid workspace context generation")

	if _, err := db.Exec("UPDATE tasks SET context_key='(' || context_key || ')', context_selection='[]' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	requireFailure("invalid task context generation")
}

func TestExplicitEmptyContextWithBrokenCatalog(t *testing.T) {
	srv, db, f, _ := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	// A regular file where a library directory should be prevents enumeration.
	skills := filepath.Join(f.Directory(pid), "skills")
	if err := os.Remove(skills); err != nil {
		t.Fatal(err)
	}
	putGuidance(t, skills, "broken library")
	url := fmt.Sprintf("%s/api/projects/%d/tasks", srv.URL, pid)
	code, body := doJSON(t, "POST", url, map[string]any{"title": "null", "context": nil})
	if code != http.StatusBadRequest {
		t.Fatal(code, body)
	}
	taskCount(t, db, pid, 0)
	code, body = doJSON(t, "POST", url, map[string]any{"title": "empty", "context": []string{}})
	if code != http.StatusCreated || body["context_error"] != nil {
		t.Fatal(code, body)
	}
	dir := taskFolder(t, db, f, taskID(t, body))
	for _, part := range []string{"skills", "memory"} {
		entries, err := os.ReadDir(filepath.Join(dir, part))
		if err != nil || len(entries) != 0 {
			t.Fatal(part, entries, err)
		}
	}
}

func TestTaskContextReadOnlyPreview(t *testing.T) {
	srv, db, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	memory := filepath.Join(home, "memory.md")
	putGuidance(t, memory, "# Original")
	code, task := doJSON(t, "POST", fmt.Sprintf("%s/api/projects/%d/tasks", srv.URL, pid), map[string]any{"title": "preview", "context": []string{"global/memory"}})
	if code != 201 {
		t.Fatal(code, task)
	}
	id := taskID(t, task)
	url := fmt.Sprintf("%s/api/tasks/%d/context", srv.URL, id)
	code, view := doJSON(t, "GET", url, nil)
	if code != 200 {
		t.Fatal(code, view)
	}
	entry := view["entries"].([]any)[0].(map[string]any)
	previewURL := url + "/" + entry["id"].(string)
	putGuidance(t, memory, "# Updated\n"+strings.Repeat("x", 300000))
	code, preview := doJSON(t, "GET", previewURL, nil)
	if code != 200 || preview["truncated"] != true || len(preview["text"].(string)) != 256<<10 {
		t.Fatal(code, preview["truncated"])
	}
	for _, index := range []string{"-1", "1"} {
		if code, _ := doJSON(t, "GET", url+"/"+filepath.Dir(entry["id"].(string))+"/"+index, nil); code != 404 {
			t.Fatal(code)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	putGuidance(t, outside, "# unrelated file")
	if err := os.Remove(memory); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, memory); err != nil {
		t.Fatal(err)
	}
	code, view = doJSON(t, "GET", url, nil)
	blocked := view["entries"].([]any)[0].(map[string]any)
	if code != 200 || blocked["description"] != "" || blocked["preview_blocked"] != true || blocked["available"] != true {
		t.Fatal(code, view)
	}
	if code, _ := doJSON(t, "GET", previewURL, nil); code != 404 {
		t.Fatal("preview followed file outside context", code)
	}
	if err := os.Remove(memory); err != nil {
		t.Fatal(err)
	}
	putGuidance(t, memory, "# Restored")
	link := filepath.Join(taskFolder(t, db, f, id), "memory", "global.md")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(memory+".other", link); err != nil {
		t.Fatal(err)
	}
	putGuidance(t, memory+".other", "# Wrong file")
	code, view = doJSON(t, "GET", url, nil)
	if code != 200 || view["entries"].([]any)[0].(map[string]any)["available"] != false {
		t.Fatal(code, view)
	}
	if code, _ := doJSON(t, "GET", previewURL, nil); code != 404 {
		t.Fatal(code)
	}
	readGuidance(t, link, "# Wrong file")
	if code, _ := doJSON(t, "DELETE", fmt.Sprintf("%s/api/tasks/%d", srv.URL, id), nil); code != 204 {
		t.Fatal(code)
	}
	replacement := createTask(t, srv, pid, "replacement")
	if taskID(t, replacement) != id {
		t.Fatal("expected task ID reuse")
	}
	if code, _ := doJSON(t, "GET", previewURL, nil); code != 404 {
		t.Fatal("old preview resolved to replacement task", code)
	}
}

func TestTaskContextBrowser(t *testing.T) {
	if os.Getenv("KAMACU_BROWSER_TEST") != "1" {
		t.Skip("requires a built frontend and Playwright")
	}
	srv, db, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	skill := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "skills"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(skill, filepath.Join(home, "skills", "example")); err != nil {
		t.Fatal(err)
	}
	putGuidance(t, filepath.Join(skill, "SKILL.md"), "---\nname: Example skill\ndescription: Check a change\n---\nUnique preview content")
	putGuidance(t, filepath.Join(home, "memory.md"), "# General preferences")
	putGuidance(t, filepath.Join(f.Directory(pid), "memory.md"), "# Project instructions")
	id := taskID(t, createTask(t, srv, pid, "Inspect context"))
	if _, err := db.Exec("UPDATE tasks SET worktree_path=NULL WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", srv.Config.Handler)
	mux.Handle("/assets/", http.FileServer(http.Dir("../../web/dist")))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "../../web/dist/index.html") })
	ui := httptest.NewServer(mux)
	defer ui.Close()
	cmd := exec.Command("node", "../../scripts/task-context-browser-check.cjs", fmt.Sprintf("%s/projects/%d/tasks/%d", ui.URL, pid, id))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestRecurringContextDefaultsAndExplicitSelections(t *testing.T) {
	srv, db, f, home := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	base := fmt.Sprintf("%s/api/projects/%d", srv.URL, pid)
	skill := func(name string) string { return filepath.Join("skills", name, "SKILL.md") }
	old := filepath.Join(home, skill("old"))
	putGuidance(t, old, "old")
	code, entries := doJSONList(t, base+"/context")
	if code != 200 {
		t.Fatal(code)
	}
	var all []string
	for _, entry := range entries {
		if entry["default"] == true {
			all = append(all, entry["id"].(string))
		}
	}
	create := func(title string, ids []string) int64 {
		t.Helper()
		req := map[string]any{"title": title}
		if ids != nil {
			req["context"] = ids
		}
		code, body := doJSON(t, "POST", base+"/tasks", req)
		if code != 201 {
			t.Fatal(code, body)
		}
		id := taskID(t, body)
		setRecurrent(t, srv, id, true)
		return id
	}
	defaults := create("defaults", nil)
	pinned := create("explicit current defaults", all)
	empty := create("no context", []string{})
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	putGuidance(t, filepath.Join(home, skill("new")), "new")

	spawn := func(id int64) int64 {
		t.Helper()
		recurrentMove(t, srv, id, "done")
		var next int64
		if err := db.QueryRow("SELECT max(id) FROM tasks").Scan(&next); err != nil {
			t.Fatal(err)
		}
		return next
	}
	next := spawn(defaults)
	readGuidance(t, filepath.Join(taskFolder(t, db, f, next), skill("new")), "new")
	putGuidance(t, filepath.Join(home, skill("later")), "later")
	readGuidance(t, filepath.Join(taskFolder(t, db, f, spawn(next)), skill("later")), "later")

	for _, id := range []int64{pinned, empty} {
		next := spawn(id)
		var same bool
		var warning sql.NullString
		if err := db.QueryRow(`SELECT context_selection=(SELECT context_selection FROM tasks WHERE id=?),
			context_error FROM tasks WHERE id=?`, id, next).Scan(&same, &warning); err != nil {
			t.Fatal(err)
		}
		if !same {
			t.Fatalf("successor %d changed the explicit selection of task %d", next, id)
		}
		if id == pinned && !strings.Contains(warning.String, `skill "old"`) {
			t.Fatalf("expected missing skill warning, got %v", warning)
		}
		if id == empty && warning.Valid {
			t.Fatalf("unexpected warning for empty context: %s", warning.String)
		}
	}
}

func TestRecurringDefaultsRetryAfterCatalogFailure(t *testing.T) {
	srv, db, f, _ := contextServer(t)
	pid := createProject(t, srv, gitRepoWithCommit(t))
	id := taskID(t, createTask(t, srv, pid, "retry defaults"))
	setRecurrent(t, srv, id, true)

	// A broken skills directory prevents catalog discovery after the move commits.
	skills := filepath.Join(f.Directory(pid), "skills")
	if err := os.Rename(skills, skills+".saved"); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	putGuidance(t, skills, "obstruction")
	recurrentMove(t, srv, id, "done")
	var next int64
	if err := db.QueryRow("SELECT id FROM tasks WHERE project_id=? AND status='todo'", pid).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if err := f.Backfill(t.Context(), db); err != nil {
		t.Fatalf("pending successor blocked startup: %v", err)
	}
	if err := os.Remove(skills); err != nil {
		t.Fatal(err)
	}
	putGuidance(t, filepath.Join(skills, "restored", "SKILL.md"), "available")
	dir, err := f.PrepareTask(t.Context(), db, next)
	if err != nil {
		t.Fatal(err)
	}
	readGuidance(t, filepath.Join(dir, "skills", "restored", "SKILL.md"), "available")
}
