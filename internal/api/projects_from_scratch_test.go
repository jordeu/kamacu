package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kamacu/internal/github"
	"kamacu/internal/session"
)

func createFromScratch(t *testing.T, srv *httptest.Server, name string) (int64, string) {
	t.Helper()
	status, body := doJSON(t, "POST", srv.URL+"/api/projects", map[string]any{"name": name})
	if status != 201 || body["from_scratch"] != true || body["managed"] != false ||
		body["github_repo"] != nil || body["name"] != strings.TrimSpace(name) {
		t.Fatalf("create from scratch: %d %v", status, body)
	}
	return int64(body["id"].(float64)), body["repo_path"].(string)
}

func TestProjectFromScratchCreatesPrivateFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir()) // No git or gh.
	srv, db, folders, _ := contextServer(t)
	base := filepath.Join(home, ".kamacu", "projects")
	name := "  ../My Idea/🌱  "
	pid, path := createFromScratch(t, srv, name)
	if filepath.Dir(path) != base || !strings.HasPrefix(filepath.Base(path), "my-idea-") {
		t.Fatalf("unexpected project folder %s", path)
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0700 {
		t.Fatalf("expected a private directory: %v %v", fi, err)
	}
	if files, err := os.ReadDir(path); err != nil || len(files) != 0 {
		t.Fatalf("expected an empty directory: %v %v", files, err)
	}
	if task := createTask(t, srv, pid, "Work without Git"); task["project_folder"] != path || task["worktree_error"] != nil {
		t.Fatalf("task required Git on PATH: %v", task)
	}
	if _, err := os.Stat(folders.Directory(pid)); err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("%s/api/projects/%d", srv.URL, pid)
	status, project := doJSON(t, "PATCH", url, map[string]any{"name": "Renamed"})
	if status != 200 || project["repo_path"] != path || project["from_scratch"] != true {
		t.Fatalf("rename changed the project location: %d %v", status, project)
	}
	if err := os.WriteFile(filepath.Join(path, "notes.txt"), []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	wsID := seedWorkspace(t, db, "Ideas")
	status, other := doJSON(t, "POST", srv.URL+"/api/projects", map[string]any{
		"name": "My idea", "repo_path": "", "repo": "", "workspace_id": wsID, "agent_id": nil,
	})
	if status != 201 || other["repo_path"] == path || other["workspace_id"] != float64(wsID) ||
		other["agent_id"] != nil || other["icon_letters"] != "MI" {
		t.Fatalf("second project with same slug: %d %v", status, other)
	}
	if status, body := doJSON(t, "DELETE", url, map[string]any{"force": true}); status != 204 {
		t.Fatal(status, body)
	}
	if data, err := os.ReadFile(filepath.Join(path, "notes.txt")); err != nil || string(data) != "keep me" {
		t.Fatalf("deleted project files: %q %v", data, err)
	}
}

func TestProjectFromScratchRejectsInvalidInputAndRollsBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	srv, db, _ := newTestServer(t)
	base := filepath.Join(home, ".kamacu", "projects")
	for _, input := range []map[string]any{
		{}, {"name": "   "}, {"name": "Idea", "workspace_id": -1},
		{"name": "Idea", "agent_id": -1}, {"name": "Idea", "repo_path": "relative"},
	} {
		if status, body := doJSON(t, "POST", srv.URL+"/api/projects", input); status != 400 {
			t.Fatalf("invalid input %v: %d %v", input, status, body)
		}
	}
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Fatalf("allocated a folder before validation: %v", err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_project BEFORE INSERT ON projects
		BEGIN SELECT RAISE(ABORT, 'cannot save project'); END`); err != nil {
		t.Fatal(err)
	}
	if status, body := doJSON(t, "POST", srv.URL+"/api/projects", map[string]any{"name": "Idea"}); status != 500 {
		t.Fatal(status, body)
	}
	if files, err := os.ReadDir(base); err != nil || len(files) != 0 || countProjects(t, db) != 0 {
		t.Fatalf("failed creation left project data: %v %v", files, err)
	}
	if err := os.Remove(base); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base, []byte("existing file"), 0600); err != nil {
		t.Fatal(err)
	}
	if status, body := doJSON(t, "POST", srv.URL+"/api/projects", map[string]any{"name": "Idea"}); status != 500 ||
		!strings.Contains(fmt.Sprint(body["error"]), "could not create project folder") {
		t.Fatalf("unexpected folder error: %d %v", status, body)
	}
	if data, err := os.ReadFile(base); err != nil || string(data) != "existing file" {
		t.Fatalf("overwrote a file blocking folder creation: %q %v", data, err)
	}
}

func TestProjectFromScratchSharesFilesAcrossTasks(t *testing.T) {
	home := gitRepoWithCommit(t)
	t.Setenv("HOME", home)
	srv, mgr, db := newAgentServer(t)
	agent := filepath.Join(home, "agent")
	if err := os.WriteFile(agent, []byte(`#!/bin/sh
git rev-parse --git-dir >/dev/null 2>&1 && exit 1
echo 'first draft' > draft.txt
echo ready
read line
`), 0700); err != nil {
		t.Fatal(err)
	}
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: agent})
	pid, path := createFromScratch(t, srv, "Notes")
	first := createTask(t, srv, pid, "Write")
	second := createTask(t, srv, pid, "Read")
	for _, task := range []map[string]any{first, second} {
		if task["project_folder"] != path || task["worktree_path"] != nil || task["branch"] != nil || task["worktree_error"] != nil {
			t.Fatalf("expected a shared directory without Git: %v", task)
		}
	}
	id := taskID(t, first)
	agentID := spawnAgentFor(t, srv, id)
	sess, _ := mgr.Get(agentID)
	waitForOutput(t, sess, []byte("ready"))
	stopAndWait(t, mgr, agentID)
	status, shell := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": second["id"]})
	if status != 201 {
		t.Fatal(status, shell)
	}
	sess, _ = mgr.Get(strID(shell))
	if err := sess.WriteInput([]byte("git rev-parse --git-dir || exec cat draft.txt\n")); err != nil {
		t.Fatal(err)
	}
	waitForOutput(t, sess, []byte("first draft"))
	stopAndWait(t, mgr, strID(shell))
	setRecurrent(t, srv, id, true)
	recurrentMove(t, srv, id, "done")
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM tasks WHERE project_id=? AND working_dir=?
		AND worktree_path IS NULL AND worktree_error IS NULL`, pid, path).Scan(&count); err != nil || count != 3 {
		t.Fatalf("tasks using shared folder after recurrence: %d %v", count, err)
	}
	if status, body := doJSON(t, "DELETE", fmt.Sprintf("%s/api/tasks/%d", srv.URL, id), nil); status != 204 {
		t.Fatal(status, body)
	}
	if _, err := os.Stat(filepath.Join(path, "draft.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestProjectFromScratchRequiresOwnConversation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, _, db, agentID, argsFile := newCodexResumeServer(t)
	pid, path := createFromScratch(t, srv, "Plans")
	assignProjectToAgent(t, db, pid, agentID)
	first := taskID(t, createTask(t, srv, pid, "First"))
	second := taskID(t, createTask(t, srv, pid, "Second"))
	const conversation = "0195abcd-1234-5678-9abc-123456789abc"
	setTaskCodexSession(t, db, first, conversation)
	if entry := agentStatusForTask(t, srv, second); entry != nil {
		t.Fatalf("offered a fallback to a different task: %v", entry)
	}
	if entry := agentStatusForTask(t, srv, first); entry["resumable"] != true {
		t.Fatalf("cannot resume saved conversation: %v", entry)
	}
	req := map[string]any{"task_id": second, "kind": "agent", "resume": true}
	if status, body := doJSON(t, "POST", srv.URL+"/api/sessions", req); status != 409 {
		t.Fatalf("allowed resume --last in shared directory: %d %v", status, body)
	}
	req["task_id"] = first
	if status, body := doJSON(t, "POST", srv.URL+"/api/sessions", req); status != 201 {
		t.Fatalf("could not resume first task: %d %v", status, body)
	}
	if args := readArgv(t, argsFile); len(args) < 2 || args[len(args)-1] != conversation {
		t.Fatalf("resumed with wrong id: %v", args)
	}
	if err := os.Rename(path, path+"-moved"); err != nil {
		t.Fatal(err)
	}
	if status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": second}); status != 409 ||
		!strings.Contains(fmt.Sprint(body["error"]), "project folder is missing") {
		t.Fatalf("missing folder: %d %v", status, body)
	}
}

func TestProjectFromScratchOpenCodeDiscovery(t *testing.T) {
	const sessions = `[
		{"id":"previous","directory":"/notes","created":1,"updated":50},
		{"id":"sibling","directory":"/notes","created":2,"updated":40},
		{"id":"current","directory":"/notes","created":3,"updated":30},
		{"id":"other","directory":"/other","created":4,"updated":60}
	]`
	for _, tc := range []struct {
		since int64
		want  string
	}{
		{0, "previous"}, // ordinary worktree
		{2, ""},         // ambiguous
		{3, "current"},  // older sibling was updated more recently
		{4, ""},         // no first turn yet
	} {
		got, err := parseOpenCodeSessionList([]byte(sessions), "/notes", tc.since)
		if err != nil || got != tc.want {
			t.Fatalf("since %d: got %q %v, want %q", tc.since, got, err, tc.want)
		}
	}

	t.Setenv("HOME", t.TempDir())
	srv, _, db, agentID, _ := newOpencodeResumeServer(t)
	pid, _ := createFromScratch(t, srv, "Notes")
	assignProjectToAgent(t, db, pid, agentID)
	first := taskID(t, createTask(t, srv, pid, "First"))
	second := taskID(t, createTask(t, srv, pid, "Second"))
	setTaskOpencodeSession(t, db, first, "sibling")
	target := taskPersistTarget(second)
	if err := target.persist(db, "sibling"); err != nil {
		t.Fatal(err)
	}
	if entry := agentStatusForTask(t, srv, second); entry != nil {
		t.Fatalf("offered a duplicate OpenCode session: %v", entry)
	}
	if err := target.persist(db, "current"); err != nil {
		t.Fatal(err)
	}
	if entry := agentStatusForTask(t, srv, second); entry["resumable"] != true {
		t.Fatalf("could not resume the new conversation: %v", entry)
	}
}

func TestProjectFromScratchFirstCommitOnlyAffectsNewTasks(t *testing.T) {
	home := gitRepoWithCommit(t) // A parent Git checkout must never be used.
	t.Setenv("HOME", home)
	gitIn(t, home, "remote", "add", "origin", "https://github.com/parent/checkout.git")
	srv, db, wt := newDiffServerDB(t)
	pid, path := createFromScratch(t, srv, "Prototype")
	status, origin := doJSON(t, "GET", fmt.Sprintf("%s/api/projects/%d/github-origin", srv.URL, pid), nil)
	if status != 200 || origin["suggestion"] != "" {
		t.Fatalf("detected parent checkout: %v", origin)
	}
	original := createTask(t, srv, pid, "First sketch")
	id := taskID(t, original)
	if original["project_folder"] != path {
		t.Fatalf("used parent checkout: %v", original)
	}
	index, err := importProjects(t.Context(), db, checkoutCache{}, nil)
	if err != nil || index["parent/checkout"] != nil {
		t.Fatalf("mapped a parent checkout to the new project: %v %v", index, err)
	}
	panel := cleanupPanelHandlers{worktreeHandlers: worktreeHandlers{db: db, wt: wt}}
	if groups, err := panel.enumerate(t.Context()); err != nil || len(groups) != 0 {
		t.Fatalf("unexpected cleanup targets: %v %v", groups, err)
	}
	// Git normally walks up to the parent if it encounters an invalid .git.
	if err := os.Mkdir(filepath.Join(path, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	broken := createTask(t, srv, pid, "Broken Git")
	if broken["worktree_path"] != nil || broken["project_folder"] != nil || broken["worktree_error"] == nil {
		t.Fatalf("silently selected a directory despite a broken repository: %v", broken)
	}
	gitIn(t, path, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(path, "draft"), []byte("v1"), 0600); err != nil {
		t.Fatal(err)
	}
	if task := createTask(t, srv, pid, "Uncommitted"); task["project_folder"] != path {
		t.Fatalf("prematurely created a worktree: %v", task)
	}
	gitIn(t, path, "add", "draft")
	gitIn(t, path, "commit", "-m", "First version")
	if status, body := doJSON(t, "POST", wtURL(srv, taskID(t, broken)), nil); status != 200 ||
		body["worktree_path"] == nil || body["worktree_error"] != nil {
		t.Fatalf("retry after repair: %d %v", status, body)
	}
	next := createTask(t, srv, pid, "Second draft")
	worktree, _ := next["worktree_path"].(string)
	if worktree == "" || worktree == path || next["project_folder"] != nil || next["branch"] == nil {
		t.Fatalf("new task missing Git worktree: %v", next)
	}
	if data, err := os.ReadFile(filepath.Join(worktree, "draft")); err != nil || string(data) != "v1" {
		t.Fatalf("worktree missing committed files: %q %v", data, err)
	}
	if status, body := doJSON(t, "POST", wtURL(srv, id), nil); status != 200 || body["project_folder"] != path {
		t.Fatalf("moved an existing task: %d %v", status, body)
	}
	if status, body := doJSON(t, "DELETE", wtURL(srv, id), map[string]any{"force": true}); status != 404 {
		t.Fatalf("treated original folder as removable: %d %v", status, body)
	}
	if status, body := doJSON(t, "GET", fmt.Sprintf("%s/api/tasks/%d/diff", srv.URL, id), nil); status != 409 {
		t.Fatalf("offered a diff for a shared folder: %d %v", status, body)
	}
	if _, err := os.Stat(filepath.Join(path, "draft")); err != nil {
		t.Fatal(err)
	}
}

func TestProjectFromScratchLinkedGitHubBeforeFirstCommit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv, db, _ := newTestServer(t)
	pid, path := createFromScratch(t, srv, "Ideas")
	if _, err := db.Exec("UPDATE projects SET github_repo='owner/repo' WHERE id=?", pid); err != nil {
		t.Fatal(err)
	}
	old := viewIssue
	t.Cleanup(func() { viewIssue = old })
	viewIssue = func(_ context.Context, repo, dir string, n int) (github.Issue, error) {
		return github.Issue{Number: n, Title: "Write a spec", URL: "https://github.com/owner/repo/issues/42", State: "open"}, nil
	}
	endpoint := fmt.Sprintf("/api/projects/%d", pid)
	status, body := doJSON(t, "POST", srv.URL+endpoint+"/issues/42/import", nil)
	if status != 201 || body["task"].(map[string]any)["project_folder"] != path {
		t.Fatalf("import issue: %d %v", status, body)
	}
	pr := httptest.NewServer(newPRReviewEnv(t, db, t.TempDir()))
	defer pr.Close()
	stubViewPR(t, func(context.Context, string, int) (github.PRDetail, error) {
		t.Error("attempted PR checkout outside a repository")
		return github.PRDetail{}, nil
	})
	if status, body := doJSON(t, "POST", pr.URL+endpoint+"/pull-requests/1/review", nil); status != 409 ||
		!strings.Contains(fmt.Sprint(body["error"]), "Git commit") {
		t.Fatalf("open review: %d %v", status, body)
	}
}
