package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"kamacu/internal/projectcontext"
	"kamacu/internal/recent"
	"kamacu/internal/tmux"
)

type importEnv struct {
	*cleanupTestEnv
	home, bin string
	srv       *httptest.Server
}

func newImportEnv(t *testing.T, installed ...string) *importEnv {
	t.Helper()
	e := &importEnv{cleanupTestEnv: newCleanupEnv(t), home: t.TempDir(), bin: t.TempDir()}
	t.Setenv("HOME", e.home)
	for _, k := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "PI_CODING_AGENT_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(k, "")
	}
	for _, name := range []string{"git", "bash"} {
		bin, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(bin, filepath.Join(e.bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", e.bin)
	for _, name := range installed {
		script := `#!/bin/sh
if [ "$1" = "--version" ]; then echo 1.6.1; exit; fi
printf '%s\n' "$(pwd -P)" "$PWD" "$(/bin/cat dirty.txt)" "$@" > "$IMPORT_ARGV"
exec /bin/cat
`
		if err := os.WriteFile(filepath.Join(e.bin, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	var dbPath string
	if err := e.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&dbPath); err != nil {
		t.Fatal(err)
	}
	folders, err := projectcontext.New(e.home, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := folders.PrepareExisting(t.Context(), e.db); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	RoutesWithProjectContext(mux, e.db, e.wt, e.mgr, tmux.Client{}, folders)
	SessionRoutes(mux, e.mgr, e.db, tmux.Client{})
	AgentRoutes(mux, e.mgr, e.db)
	DiffRoutes(mux, e.db, e.wt, e.mgr)
	WorktreeRoutes(mux, e.db, e.wt, e.mgr, tmux.Client{})
	WorktreeCleanupRoutes(mux, e.db, e.wt, e.mgr, tmux.Client{}, nil)
	e.srv = httptest.NewServer(mux)
	t.Cleanup(func() {
		e.srv.Close()
		for _, info := range e.mgr.List() {
			e.mgr.StopAllForTask(info.TaskID)
		}
	})
	return e
}

func (e *importEnv) history(t *testing.T, engine, cwd string) (selectedSession, string) {
	t.Helper()
	key := recent.Key{Engine: engine, ID: uuid.NewString()}
	var path, data string
	switch engine {
	case "claude":
		path = filepath.Join(e.home, ".claude/projects/-example", key.ID+".jsonl")
		data = fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"gitBranch":"main","message":{"role":"user","content":"Fix search"}}`, key.ID, cwd)
	case "codex":
		path = filepath.Join(e.home, ".codex/sessions/2026/12/18/rollout-2026-12-18T10-30-00-"+key.ID+".jsonl")
		data = fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q,"git":{"branch":"main"}}}
{"type":"event_msg","payload":{"type":"user_message","message":"Fix search"}}`, key.ID, cwd)
	case "pi":
		path = filepath.Join(e.home, ".pi/agent/sessions/--example--", "2026-12-18T00-00-00-000Z_"+key.ID+".jsonl")
		data = fmt.Sprintf(`{"type":"session","id":%q,"cwd":%q}
{"type":"message","message":{"role":"user","content":"Fix search"}}`, key.ID, cwd)
	case "opencode":
		key.ID = "ses_test"
		path = filepath.Join(e.home, ".local/share/opencode/opencode.db")
	case "antigravity":
		path = filepath.Join(e.home, ".gemini/antigravity-cli/conversations", key.ID+".db")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if engine == "antigravity" {
		db, err := sql.Open("sqlite", filepath.Join(filepath.Dir(path), "..", "conversation_summaries.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		ddl, err := os.ReadFile("../recent/testdata/antigravity.sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(ddl)); err != nil {
			t.Fatal(err)
		}
		uri := (&url.URL{Scheme: "file", Path: cwd}).String()
		if _, err := db.Exec("INSERT INTO conversation_summaries(conversation_id,title,workspace_uris,last_modified_time) VALUES(?,'Fix search',json_array(?),?)", key.ID, uri, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	if engine == "opencode" {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		ddl, err := os.ReadFile("../recent/testdata/opencode.sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(ddl)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE session SET directory=?, time_updated=? WHERE id=?", cwd, time.Now().UnixMilli(), key.ID); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(path, []byte(data+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return selectedSession{Key: key}, path
}

func (e *importEnv) request(t *testing.T, method, path string, body any, want int) map[string]any {
	t.Helper()
	status, result := doJSON(t, method, e.srv.URL+"/api/"+path, body)
	if status != want {
		t.Fatalf("%s %s => %d, want %d: %v", method, path, status, want, result)
	}
	return result
}

func (e *importEnv) preview(t *testing.T, query string) importProposal {
	t.Helper()
	var p importProposal
	raw, _ := json.Marshal(e.request(t, "GET", "session-import"+query, nil, 200))
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func (e *importEnv) apply(t *testing.T, req importRequest) importResult {
	t.Helper()
	var result importResult
	raw, _ := json.Marshal(e.request(t, "POST", "session-import", req, 200))
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSessionImportPreviewAndConfirm(t *testing.T) {
	e := newImportEnv(t, "claude", "codex")
	if e.request(t, "GET", "setup", nil, 200)["needed"] != true {
		t.Fatal("expected first launch")
	}
	repo, linked := makeRepoAndWorktree(t)
	other := gitRepoWithCommit(t)
	gitIn(t, repo, "remote", "add", "origin", "git@github.com:Org/Example.git")
	gitIn(t, other, "remote", "add", "origin", "https://github.com/org/example.git")
	claude, _ := e.history(t, "claude", repo)
	codex, _ := e.history(t, "codex", linked)
	otherCodex, _ := e.history(t, "codex", other)
	e.history(t, "claude", e.home)
	_, old := e.history(t, "pi", repo)
	longAgo := time.Now().Add(-10 * 24 * time.Hour)
	if err := os.Chtimes(old, longAgo, longAgo); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(e.home, ".config/opencode"), 0700); err != nil {
		t.Fatal(err)
	}
	p := e.preview(t, "")
	if len(p.Agents) != 5 || len(p.Projects) != 1 || p.Skipped != 1 || len(p.Projects[0].Sessions) != 3 || !strings.EqualFold(p.Projects[0].Repo, "Org/Example") {
		t.Fatalf("proposal %+v, projects %+v", p, p.Projects)
	}
	for _, a := range p.Agents {
		if a.InUse != (a.Engine != "antigravity") || a.Installed != (a.Engine == "claude" || a.Engine == "codex") || (a.LastUsed == nil) != (a.Engine == "opencode" || a.Engine == "antigravity") {
			t.Errorf("detection %+v", a)
		}
	}
	if !slices.ContainsFunc(p.Projects[0].Sessions, func(s proposedSession) bool {
		return s.CWD == linked && s.RecordedBranch == "main" && s.Branch == "feature"
	}) {
		t.Fatal("branch drift hidden")
	}
	if len(e.preview(t, "?days=14").Projects[0].Sessions) != 4 {
		t.Fatal("adjustable time window")
	}
	first := e.preview(t, "?limit=2")
	last := e.preview(t, "?limit=2&offset=2")
	if first.NextOffset != 2 || last.NextOffset != 0 || len(first.Projects[0].Sessions) != 2 ||
		len(last.Projects[0].Sessions) != 1 || last.Projects[0].Sessions[0].Key != p.Projects[0].Sessions[2].Key {
		t.Fatal("pagination must count only eligible sessions")
	}
	e.request(t, "GET", "session-import?limit=101", nil, 400)
	e.request(t, "GET", "session-import?limit=5&offset=-1", nil, 400)
	e.request(t, "GET", "session-import?days=0", nil, 400)
	if e.request(t, "GET", "setup", nil, 200)["needed"] != true {
		t.Fatal("preview mutated setup")
	}
	req := importRequest{WorkspaceName: "Work", Sessions: []selectedSession{claude, codex, codex}, DefaultEngine: "codex", CompleteSetup: true}
	out := e.apply(t, req)
	if out.WorkspaceID == 1 || out.ProjectsCreated != 1 || len(out.Tasks) != 2 || out.Tasks[0].ProjectID != out.Tasks[1].ProjectID {
		t.Fatalf("result %+v", out)
	}
	project := e.request(t, "GET", "projects/"+itoa(out.Tasks[0].ProjectID), nil, 200)
	if project["managed"] != false || project["github_repo"] != "Org/Example" || project["repo_path"] != canonicalPath(repo) {
		t.Errorf("project %v", project)
	}
	if e.request(t, "GET", "setup", nil, 200)["needed"] != false {
		t.Fatal("setup did not persist")
	}
	again := e.apply(t, req)
	if again.WorkspaceID != out.WorkspaceID || again.ProjectsCreated != 0 || !again.Tasks[0].Existing || again.Tasks[1].TaskID != out.Tasks[1].TaskID {
		t.Fatalf("repeat import %+v", again)
	}
	p = e.preview(t, "")
	if p.AlreadyImported != 2 || len(p.Projects) != 1 || p.Projects[0].ProjectID != out.Tasks[0].ProjectID || len(p.Projects[0].Sessions) != 1 {
		t.Fatalf("second preview %+v", p)
	}
	third := e.apply(t, importRequest{Sessions: []selectedSession{otherCodex}, WorkspaceName: "Unused"})
	if third.ProjectsCreated != 0 || third.Tasks[0].WorkspaceID != out.WorkspaceID || third.WorkspaceID != out.WorkspaceID {
		t.Fatalf("existing project moved %+v", third)
	}
	var count int
	if err := e.db.QueryRow("SELECT count(*) FROM workspaces").Scan(&count); err != nil || count != 2 {
		t.Fatalf("unused workspace created: %d %v", count, err)
	}
	if err := e.db.QueryRow(`SELECT count(*) FROM tasks t JOIN agents a ON a.id=t.agent_id WHERE t.adopted_root IS NOT NULL AND t.context_key IS NOT NULL AND t.context_error IS NULL AND (a.engine='claude' AND t.claude_session_id IS NOT NULL OR a.engine='codex' AND t.codex_session_id IS NOT NULL AND a.is_default=1)`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("expected 3 prepared, pinned tasks: %d %v", count, err)
	}
}

func TestSessionImportResume(t *testing.T) {
	e := newImportEnv(t, "claude", "codex", "opencode", "pi", "agy")
	repo := gitRepoWithCommit(t)
	cwd := filepath.Join(repo, "nested folder")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "dirty.txt"), []byte("original change"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("change outside cwd\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before := gitOut(t, repo, "status", "--short")
	for _, engine := range []string{"claude", "codex", "opencode", "pi", "antigravity"} {
		t.Run(engine, func(t *testing.T) {
			s, path := e.history(t, engine, cwd)
			out := e.apply(t, importRequest{Sessions: []selectedSession{s}})
			if len(out.Tasks) != 1 {
				t.Fatalf("tasks %+v", out)
			}
			id := out.Tasks[0].TaskID
			task := e.request(t, "GET", "tasks/"+itoa(id), nil, 200)
			if task["status"] != "todo" || task["worktree_path"] != cwd || task["branch"] != "main" || task["adopted"] != true {
				t.Fatalf("task %+v", task)
			}
			if a := agentStatusForTask(t, e.srv, id); a["resumable"] != true || a["resumeFallback"] == true {
				t.Fatalf("status %+v", a)
			}
			diff := e.request(t, "GET", "tasks/"+itoa(id)+"/diff", nil, 200)
			if diff["worktreePath"] != canonicalPath(repo) {
				t.Fatalf("diff root = %v, want checkout %q", diff["worktreePath"], repo)
			}
			if files := diff["files"].([]any); len(files) != 2 || files[1].(map[string]any)["path"] != "nested folder/dirty.txt" {
				t.Fatalf("diff is not relative to the original checkout: %+v", files)
			}
			record := filepath.Join(t.TempDir(), "argv")
			t.Setenv("IMPORT_ARGV", record)
			req := map[string]any{"task_id": id, "kind": "agent", "resume": true}
			start := e.request(t, "POST", "sessions", req, 201)
			want := map[string][]string{
				"claude":      {"--resume", s.ID},
				"codex":       {"--no-alt-screen", "resume", s.ID},
				"opencode":    {"-s", s.ID},
				"pi":          {"--session-dir", canonicalPath(filepath.Dir(path)), "--session", s.ID},
				"antigravity": {"--no-server", "--conversation", s.ID},
			}[engine]
			want = append([]string{canonicalPath(cwd), cwd, "original change"}, want...)
			if got := readArgv(t, record); !slices.Equal(got, want) {
				t.Fatalf("launch %q want %q", got, want)
			}
			stopAndWait(t, e.mgr, start["id"].(string))
			if got := e.request(t, "GET", "tasks/"+itoa(id), nil, 200)["status"]; got != "in_progress" {
				t.Fatalf("status on resume %v", got)
			}
			if err := os.Rename(path, path+".missing"); err != nil {
				t.Fatal(err)
			}
			e.request(t, "POST", "sessions", req, 409)
		})
	}
	if after := gitOut(t, repo, "status", "--short"); after != before {
		t.Fatalf("checkout changed: %q -> %q", before, after)
	}
	if list := gitOut(t, repo, "worktree", "list"); strings.Count(list, "\n") != 0 {
		t.Fatalf("unexpected worktrees: %s", list)
	}
}

func TestSessionImportConcurrentRetries(t *testing.T) {
	e := newImportEnv(t, "claude")
	repo := gitRepoWithCommit(t)
	s, _ := e.history(t, "claude", repo)
	body, err := json.Marshal(importRequest{WorkspaceName: "Concurrent", Sessions: []selectedSession{s}})
	if err != nil {
		t.Fatal(err)
	}
	const n = 4
	replies := make(chan *httptest.ResponseRecorder, n)
	for range n {
		go func() {
			rec := httptest.NewRecorder()
			e.srv.Config.Handler.ServeHTTP(rec, httptest.NewRequest("POST", "/api/session-import", strings.NewReader(string(body))))
			replies <- rec
		}()
	}
	created := 0
	for range n {
		rec := <-replies
		var result importResult
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || len(result.Tasks) != 1 {
			t.Errorf("retry failed: %d %s", rec.Code, rec.Body.String())
			continue
		}
		if !result.Tasks[0].Existing {
			created++
		}
	}
	var unique bool
	if err := e.db.QueryRow(`SELECT (SELECT COUNT(*) FROM projects)=1 AND (SELECT COUNT(*) FROM tasks)=1
		AND (SELECT COUNT(*) FROM workspaces WHERE name='Concurrent')=1`).Scan(&unique); err != nil || !unique || created != 1 {
		t.Fatalf("concurrent confirmation created %d new tasks, unique=%v err=%v", created, unique, err)
	}
}

func TestSessionImportExcludesScratchpadAndNativeTasks(t *testing.T) {
	e := newImportEnv(t, "claude", "codex")
	repo := gitRepoWithCommit(t)
	global, _ := e.history(t, "claude", repo)
	local, _ := e.history(t, "codex", repo)
	id := taskID(t, createTask(t, e.srv, createProject(t, e.srv, repo), "Already here"))
	if _, err := e.db.Exec("UPDATE global_task SET claude_session_id=?", global.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec("UPDATE tasks SET codex_session_id=?,status='done' WHERE id=?", local.ID, id); err != nil {
		t.Fatal(err)
	}
	if p := e.preview(t, ""); len(p.Projects) != 0 || p.AlreadyImported != 2 {
		t.Fatalf("offered existing sessions: %+v", p)
	}
	e.request(t, "POST", "session-import", importRequest{Sessions: []selectedSession{global}}, 409)
	result := e.apply(t, importRequest{Sessions: []selectedSession{local}})
	if len(result.Tasks) != 1 || !result.Tasks[0].Existing || result.Tasks[0].TaskID != id {
		t.Fatalf("lost native owner: %+v", result)
	}
}

func TestSessionImportRecurrenceKeepsOriginalConversation(t *testing.T) {
	e := newImportEnv(t, "claude")
	s, _ := e.history(t, "claude", gitRepoWithCommit(t))
	task := e.apply(t, importRequest{Sessions: []selectedSession{s}}).Tasks[0]
	if _, err := e.db.Exec("UPDATE tasks SET recurrent=1 WHERE id=?", task.TaskID); err != nil {
		t.Fatal(err)
	}
	e.request(t, "POST", "tasks/"+itoa(task.TaskID)+"/move", map[string]string{"status": "done"}, 200)
	var safe bool
	if err := e.db.QueryRow(`SELECT (SELECT count(*) FROM tasks WHERE claude_session_id=? AND adopted_root IS NOT NULL AND status='done')=1
		AND (SELECT count(*) FROM tasks WHERE claude_session_id IS NULL AND adopted_root IS NULL AND status='todo' AND worktree_path IS NOT NULL)=1`, s.ID).Scan(&safe); err != nil || !safe {
		t.Fatalf("recurrence carried an imported session to a fresh checkout: %v", err)
	}
}

func TestSessionImportProtectsLinkedCheckoutAfterDeletion(t *testing.T) {
	e := newImportEnv(t, "claude")
	repo, linked := makeRepoAndWorktree(t)
	cwd := filepath.Join(linked, "sub")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	dirty := filepath.Join(cwd, "dirty")
	if err := os.WriteFile(dirty, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	s, _ := e.history(t, "claude", cwd)
	out := e.apply(t, importRequest{Sessions: []selectedSession{s}})
	id := out.Tasks[0].TaskID
	pid := out.Tasks[0].ProjectID
	path := "tasks/" + itoa(id)
	if _, err := e.db.Exec("UPDATE tasks SET status='done' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	force := map[string]any{"repo": repo, "path": linked, "task_id": id, "force": true, "stop_sessions": true}
	e.request(t, "DELETE", path+"/worktree", force, 409)
	e.request(t, "POST", "worktrees/clear-pointer", force, 409)
	e.request(t, "POST", "worktrees/remove", force, 404)
	e.request(t, "POST", path+"/worktree", nil, 200)
	if got := e.request(t, "GET", path, nil, 200); got["worktree_path"] != cwd || got["adopted"] != true {
		t.Fatalf("pointer lost %v", got)
	}
	e.request(t, "DELETE", path, nil, 204)
	e.request(t, "POST", "worktrees/remove", force, 404)
	removed, reason, err := CleanupWorktreeGated(t.Context(), e.db, e.wt, e.mgr, tmux.Client{}, 0, repo, linked, true, true)
	if removed || err != nil || reason != adoptedReason {
		t.Fatalf("orphan force cleanup = %v %q %v", removed, reason, err)
	}
	e.request(t, "DELETE", "projects/"+itoa(pid), map[string]bool{"force": true}, 204)
	if data, err := os.ReadFile(dirty); err != nil || string(data) != "preserve" {
		t.Fatalf("checkout was destroyed: %q, %v", data, err)
	}
	if got := gitOut(t, linked, "branch", "--show-current"); got != "feature" {
		t.Fatalf("branch %q", got)
	}
}

func TestSessionImportProtectsManagedClone(t *testing.T) {
	e := newImportEnv(t, "claude")
	repo := gitRepoWithCommit(t)
	pid := seedProject(t, e.db, repo)
	if _, err := e.db.Exec("UPDATE projects SET managed=1 WHERE id=?", pid); err != nil {
		t.Fatal(err)
	}
	s, _ := e.history(t, "claude", repo)
	out := e.apply(t, importRequest{Sessions: []selectedSession{s}})
	if out.Tasks[0].ProjectID != pid {
		t.Fatalf("wrong project %+v", out)
	}
	e.request(t, "DELETE", "projects/"+itoa(pid), map[string]bool{"force": true}, 409)
	if _, err := os.Stat(filepath.Join(repo, "file.txt")); err != nil {
		t.Fatalf("deleted managed checkout: %v", err)
	}
}

func TestSessionImportAttach(t *testing.T) {
	e := newImportEnv(t, "claude", "codex")
	repo := gitRepoWithCommit(t)
	pid := createProject(t, e.srv, repo)
	task := createTask(t, e.srv, pid, "My task")
	id := taskID(t, task)
	otherTask := createTask(t, e.srv, pid, "Other")
	otherID := taskID(t, otherTask)
	wrong, _ := e.history(t, "codex", gitRepoWithCommit(t))
	e.request(t, "POST", "session-import", importRequest{TaskID: &id, Sessions: []selectedSession{wrong}}, 409)
	s, _ := e.history(t, "codex", repo)
	req := importRequest{TaskID: &id, Sessions: []selectedSession{s}}
	terminal := e.request(t, "POST", "sessions", map[string]any{"task_id": id, "kind": "bash"}, 201)
	e.request(t, "POST", "session-import", req, 409)
	stopAndWait(t, e.mgr, terminal["id"].(string))
	out := e.apply(t, req)
	if out.Tasks[0].TaskID != id || out.Tasks[0].PreviousWorktree != task["worktree_path"] {
		t.Fatalf("attach %+v", out)
	}
	if _, err := os.Stat(task["worktree_path"].(string)); err != nil {
		t.Fatalf("previous worktree removed: %v", err)
	}
	got := e.request(t, "GET", "tasks/"+itoa(id), nil, 200)
	if got["title"] != "My task" || got["worktree_path"] != repo || got["adopted"] != true {
		t.Fatalf("attached %v", got)
	}
	if !e.apply(t, req).Tasks[0].Existing {
		t.Fatal("did not recognize existing conversation")
	}
	req.TaskID = &otherID
	e.request(t, "POST", "session-import", req, 409)
	another, _ := e.history(t, "claude", repo)
	e.request(t, "POST", "session-import", importRequest{TaskID: &id, Sessions: []selectedSession{another}}, 409)
}

func TestSessionImportSetupAfterManualProject(t *testing.T) {
	e := newImportEnv(t)
	id := createProject(t, e.srv, gitRepoWithCommit(t))
	e.request(t, "DELETE", "projects/"+itoa(id), nil, 204)
	if e.request(t, "GET", "setup", nil, 200)["needed"] != false {
		t.Fatal("removing the final manually added project repeated first-run setup")
	}
}

func TestSessionImportAttachChoosesTargetClone(t *testing.T) {
	e := newImportEnv(t, "claude")
	one, two := gitRepoWithCommit(t), gitRepoWithCommit(t)
	for _, repo := range []string{one, two} {
		gitIn(t, repo, "remote", "add", "origin", "https://github.com/example/shared.git")
	}
	createProject(t, e.srv, one)
	pid := createProject(t, e.srv, two)
	id := taskID(t, createTask(t, e.srv, pid, "Use this board"))
	s, _ := e.history(t, "claude", two)
	out := e.apply(t, importRequest{TaskID: &id, Sessions: []selectedSession{s}})
	if out.Tasks[0].ProjectID != pid || out.Tasks[0].TaskID != id {
		t.Fatalf("wrong target %+v", out)
	}
}

func TestSessionImportNeverResumesByDirectory(t *testing.T) {
	e := newImportEnv(t, "claude", "codex")
	repo := gitRepoWithCommit(t)
	s, _ := e.history(t, "claude", repo)
	e.history(t, "codex", repo)
	id := e.apply(t, importRequest{Sessions: []selectedSession{s}}).Tasks[0].TaskID
	// Switching engines must not offer Codex's directory-based fallback.
	if _, err := e.db.Exec("UPDATE tasks SET agent_id=(SELECT id FROM agents WHERE engine='codex') WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if a := agentStatusForTask(t, e.srv, id); a != nil {
		t.Fatalf("unsafe resume offered: %+v", a)
	}
	e.request(t, "POST", "sessions", map[string]any{"task_id": id, "kind": "agent", "resume": true}, 409)
}

func TestSessionImportValidationAndRollback(t *testing.T) {
	e := newImportEnv(t, "claude", "codex")
	repo := gitRepoWithCommit(t)
	s, _ := e.history(t, "codex", repo)
	e.history(t, "codex", repo)
	e.history(t, "claude", repo)
	if got := e.preview(t, "").Suggested; got != "codex" {
		t.Fatalf("suggestion = %s", got)
	}
	stale, path := e.history(t, "claude", repo)
	if err := os.Rename(path, path+".missing"); err != nil {
		t.Fatal(err)
	}
	req := importRequest{WorkspaceName: "New", DefaultEngine: "codex", CompleteSetup: true, Sessions: []selectedSession{s, stale}}
	e.request(t, "POST", "session-import", req, 409)
	s.ExpectedCWD = t.TempDir()
	req.Sessions = []selectedSession{s}
	e.request(t, "POST", "session-import", req, 409)
	s.ExpectedCWD = ""
	main := "main"
	s.ExpectedBranch = &main
	gitIn(t, repo, "switch", "-c", "different")
	req.Sessions = []selectedSession{s}
	e.request(t, "POST", "session-import", req, 409)
	s.ID = "../not-a-file"
	req.Sessions = []selectedSession{s}
	e.request(t, "POST", "session-import", req, 400)
	e.request(t, "POST", "session-import", map[string]any{"sessions": []any{map[string]string{"engine": "codex", "session_id": uuid.NewString(), "cwd": e.home}}}, 400)
	e.request(t, "POST", "session-import", importRequest{CompleteSetup: true, DefaultEngine: "pi"}, 409)
	var intact bool
	if err := e.db.QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM tasks) AND NOT EXISTS(SELECT 1 FROM projects)
		AND NOT EXISTS(SELECT 1 FROM adopted_directories) AND (SELECT count(*) FROM workspaces)=1
		AND (SELECT engine FROM agents WHERE is_default=1)='claude'`).Scan(&intact); err != nil || !intact {
		t.Fatalf("partial import %v %v", intact, err)
	}
	if e.request(t, "GET", "setup", nil, 200)["needed"] != true {
		t.Fatal("failed confirmation completed setup")
	}
	e.apply(t, importRequest{CompleteSetup: true})
	if e.request(t, "GET", "setup", nil, 200)["needed"] != false {
		t.Fatal("skip was forgotten")
	}
}

// Opt in with a built frontend and Playwright. Keep the helper's real PATH
// and browser cache separate from the deliberately tiny test agent profile.
func TestSessionImportBrowser(t *testing.T) {
	if os.Getenv("KAMACU_BROWSER_TEST") != "1" {
		t.Skip("requires a built frontend and Playwright")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	env := os.Environ()
	e := newImportEnv(t, "claude", "codex", "agy", "code")
	t.Setenv("VISUAL", "code")
	repo := gitRepoWithCommit(t)
	gitIn(t, repo, "remote", "add", "origin", "git@github.com:example/Atlas.git")
	_, codex := e.history(t, "codex", repo)
	body, err := os.ReadFile(codex)
	if err != nil {
		t.Fatal(err)
	}
	other := strings.NewReplacer("Fix search", "Improve keyboard navigation", `"branch":"main"`, `"branch":"previous"`)
	if err := os.WriteFile(codex, []byte(other.Replace(string(body))), 0600); err != nil {
		t.Fatal(err)
	}
	_, old := e.history(t, "pi", repo)
	ago := time.Now().Add(-10 * 24 * time.Hour)
	if err := os.Chtimes(old, ago, ago); err != nil {
		t.Fatal(err)
	}
	s, _ := e.history(t, "claude", repo)
	mux := http.NewServeMux()
	mux.Handle("/api/", e.srv.Config.Handler)
	mux.Handle("/assets/", http.FileServer(http.Dir("../../web/dist")))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "../../web/dist/index.html") })
	ui := httptest.NewServer(BrowserOriginGuard(mux, nil, nil))
	defer ui.Close()
	cmd := exec.CommandContext(t.Context(), node, "../../scripts/session-import-browser-check.cjs", ui.URL)
	cmd.Env = env
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser acceptance: %v\n%s", err, output)
	}
	var id string
	if err := e.db.QueryRow("SELECT claude_session_id FROM tasks").Scan(&id); err != nil || id != s.ID {
		t.Fatalf("wrong selection %s %v", id, err)
	}
}
