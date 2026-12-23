package mcp

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"kamacu/internal/api"
	"kamacu/internal/artifact"
	"kamacu/internal/github"
	"kamacu/internal/inbox"
	"kamacu/internal/inboxagent"
	"kamacu/internal/integration"
	"kamacu/internal/monitor"
	"kamacu/internal/notifications"
	"kamacu/internal/presence"
	"kamacu/internal/projectcontext"
	"kamacu/internal/quota"
	"kamacu/internal/session"
	"kamacu/internal/settings"
	"kamacu/internal/store"
	"kamacu/internal/telegram"
	"kamacu/internal/tmux"
	"kamacu/internal/update"
	"kamacu/internal/worktree"
)

// Exercise SDK validation, HTTP, SQLite, Git and PTYs together. No live
// Kamacu data, remote services, provider CLIs or Git remotes are used.
type testApp struct {
	client *mcp.ClientSession
	db     *sql.DB
	box    *inbox.Service
	mgr    *session.Manager
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("GEMINI_CLI_HOME", "")
	t.Setenv("GOOGLE_GENAI_USE_GCA", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HISTFILE", os.DevNull)
	dbPath := filepath.Join(home, "kamacu.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := settings.Set(db, settings.KeyWorktreeBase, root); err != nil {
		t.Fatal(err)
	}
	folders, err := projectcontext.New(home, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := folders.PrepareExisting(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "memory.md"), []byte("Shared memory"), 0600); err != nil {
		t.Fatal(err)
	}
	mgr := session.NewManager()
	t.Cleanup(func() {
		for _, info := range mgr.List() {
			if s, ok := mgr.Get(info.ID); ok {
				s.Stop()
				select {
				case <-s.Done():
				case <-time.After(5 * time.Second):
					t.Error("could not shut down test session")
				}
			}
		}
	})
	box := inbox.New(db, func(id string) inbox.Session { return inbox.Session{Live: id == "s" || id == "s2", Global: true} })
	t.Cleanup(box.Close)
	files, err := artifact.New(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wt := worktree.NewService(root)
	mux := http.NewServeMux()
	api.RoutesWithProjectContext(mux, db, wt, mgr, tmux.Client{}, folders)
	api.SessionRoutes(mux, mgr, db, tmux.Client{}, t.Context())
	api.WorktreeRoutes(mux, db, wt, mgr, tmux.Client{})
	api.WorktreeCleanupRoutes(mux, db, wt, mgr, tmux.Client{}, nil)
	api.DiffRoutes(mux, db, wt, mgr)
	api.GlobalRoutes(mux, db, mgr, tmux.Client{})
	api.AgentRoutes(mux, mgr, db)
	api.IntegrationRoutes(mux, integration.New(home, filepath.Join(home, ".config"), filepath.Join(home, "kamacu")))
	api.PullRequestRoutes(mux, db, github.New(github.Config{}), wt, folders)
	api.ActivityRoutes(mux, db, nil)
	api.PresenceRoutes(mux, presence.NewTracker(), "test-instance-secret")
	api.UsageRoutes(mux, quota.New(map[string]quota.Config{
		quota.Claude: {UserAgent: "test"},
		quota.Gemini: {CredentialsPath: filepath.Join(home, "no-credentials")},
	}))
	api.UpdateRoutes(t.Context(), mux, update.New("dev", nil))
	api.TelegramRoutes(mux, telegram.New(t.Context(), db, box, nil, filepath.Join(home, "telegram")))
	api.MonitorRoutes(mux, db, nil)
	api.ArtifactRoutes(mux, files, "test-instance-secret")
	api.InboxRoutes(mux, box, "test-instance-secret")
	api.InboxAgentRoutes(mux, &inboxagent.Service{DB: db, Inbox: box, Metrics: &monitor.Metrics{}})
	api.NotificationRoutes(mux, notifications.New(db, box, nil, nil))
	httpServer := httptest.NewServer(mux)
	t.Cleanup(httpServer.Close)
	b := &bridge{base: httpServer.URL, client: httpServer.Client(), token: "test-instance-secret", taskID: -1}
	return &testApp{client: connectTools(t, newServer("test", b), nil), db: db, box: box, mgr: mgr}
}

func (app *testApp) call(t *testing.T, name string, args fields) fields {
	t.Helper()
	res, err := app.client.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError || len(res.Content) == 0 || res.StructuredContent == nil {
		wire, _ := json.Marshal(res)
		t.Fatalf("%s: %s", name, wire)
	}
	out, ok := res.StructuredContent.(fields)
	if !ok {
		t.Fatalf("%s: expected structured object, got %T", name, res.StructuredContent)
	}
	return out
}

func (app *testApp) fail(t *testing.T, name string, args fields, want string) {
	t.Helper()
	res, err := app.client.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || !res.IsError || len(res.Content) == 0 || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, want) {
		t.Fatalf("%s: expected tool error containing %q, got %+v %v", name, want, res, err)
	}
}

func fixtureRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	initFixtureRepo(t, repo)
	return repo
}

func initFixtureRepo(t *testing.T, repo string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, "notes.txt"), []byte("before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", "main"}, {"add", "notes.txt"}, {"-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-m", "fixture"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
}

func TestMCPProjectFromScratch(t *testing.T) {
	app := newTestApp(t)
	project := app.call(t, "create_project", fields{"name": "Prototype"})
	folder, ok := project["repo_path"].(string)
	if !ok || !filepath.IsAbs(folder) || project["from_scratch"] != true || project["managed"] != false {
		t.Fatal(project)
	}
	makeTask := func(title string) fields {
		return app.call(t, "create_task", fields{"project_id": project["id"], "title": title})
	}
	first := makeTask("First")
	if first["project_folder"] != folder || first["worktree_path"] != nil || makeTask("Second")["project_folder"] != folder {
		t.Fatal("expected a shared project folder", first)
	}
	initFixtureRepo(t, folder)
	next := makeTask("After first commit")
	if next["worktree_path"] == nil || next["worktree_path"] == folder || next["project_folder"] != nil {
		t.Fatal("expected a new worktree", next)
	}
	if got := app.call(t, "get_task", fields{"task_id": first["id"]}); got["project_folder"] != folder {
		t.Fatal("first task must keep its original folder", got)
	}
}

func TestMCPWorkspaceUsagePanels(t *testing.T) {
	app := newTestApp(t)
	ws := app.call(t, "create_workspace", fields{"name": "Testing", "usage_panels": []string{"gemini"}})
	if !reflect.DeepEqual(ws["usage_panels"], []any{"gemini"}) {
		t.Fatal(ws)
	}
	for _, panels := range [][]any{{"openai", "gemini"}, {}} {
		got := app.call(t, "update_workspace", fields{"workspace_id": ws["id"], "usage_panels": panels})
		if !reflect.DeepEqual(got["usage_panels"], panels) {
			t.Fatal(got)
		}
	}
	for _, provider := range quota.ProviderIDs() {
		if got := app.call(t, "get_usage", fields{"provider": provider, "refresh": true}); got["state"] != "no_credentials" {
			t.Fatal(provider, got)
		}
	}
}

func TestMCPNotificationMutes(t *testing.T) {
	app := newTestApp(t)
	ws := app.call(t, "create_workspace", fields{"name": "Testing"})["id"]
	project := app.call(t, "create_project", fields{"repo_path": fixtureRepo(t), "workspace_id": ws})
	for _, muted := range []bool{true, false} {
		if got := app.call(t, "update_workspace", fields{"workspace_id": ws, "notifications_muted": muted}); got["notifications_muted"] != muted {
			t.Fatal(got)
		}
		if got := app.call(t, "update_project", fields{"project_id": project["id"], "notifications_muted": muted}); got["notifications_muted"] != muted {
			t.Fatal(got)
		}
	}
}

func TestMCPBoardAndDiff(t *testing.T) {
	app := newTestApp(t)
	ws := app.call(t, "create_workspace", fields{"name": "Testing"})["id"]
	agent := app.call(t, "create_agent", fields{"name": "Fixture", "command": "echo", "model_argument": "--model {{model}}", "models": []string{"small"}})["id"]
	app.call(t, "update_workspace", fields{"workspace_id": ws, "default_agent_id": agent})
	project := app.call(t, "create_project", fields{"repo_path": fixtureRepo(t), "workspace_id": ws, "agent_id": nil})
	id := project["id"]
	if project["agent_id"] != nil || project["workspace_id"] != ws {
		t.Fatal(project)
	}
	if updated := app.call(t, "update_project", fields{"project_id": id, "pinned": true}); updated["pinned"] != true {
		t.Fatal(updated)
	}
	makeTask := func(title string) fields { return app.call(t, "create_task", fields{"project_id": id, "title": title}) }
	first, task := makeTask("First"), makeTask("Second")
	target := fields{"task_id": task["id"]}
	app.call(t, "set_setting", fields{"key": "github_integration", "value": "off"})
	pr := fields{"repository": "https://github.com/acme/demo/pull/42"}
	link := fields{"task_id": task["id"], "repository": pr["repository"], "role": "implementation", "evidence": "Created this change"}
	app.call(t, "set_task_pr_link", link)
	if got := app.call(t, "get_task_pr_context", target); len(got["links"].([]any)) != 1 {
		t.Fatal(got)
	}
	if got := app.call(t, "get_pr_context", pr); len(got["related_work"].([]any)) != 1 {
		t.Fatal(got)
	}
	app.call(t, "list_task_pr_statuses", fields{"project_id": id})
	app.call(t, "refresh_task_pr_status", fields{"project_id": id, "repository": "acme/demo", "number": 42})
	link["role"] = "incidental"
	app.call(t, "set_task_pr_link", link)
	if got := app.call(t, "get_pr_context", pr); len(got["related_work"].([]any)) != 0 {
		t.Fatal(got)
	}
	tree, ok := task["worktree_path"].(string)
	if !ok {
		t.Fatal(task)
	}
	if got := app.call(t, "get_task_worktree", target); got["path"] != tree {
		t.Fatal(got)
	}
	view := app.call(t, "get_task_context", target)
	found := false
	for _, raw := range view["entries"].([]any) {
		e := raw.(fields)
		if e["kind"] != "memory" {
			continue
		}
		gen, n, _ := strings.Cut(e["id"].(string), "/")
		idx, err := strconv.Atoi(n)
		if err != nil {
			t.Fatal(err)
		}
		preview := app.call(t, "get_task_context_entry", fields{"task_id": task["id"], "generation": gen, "index": idx})
		if preview["text"] != "Shared memory" {
			t.Fatal(preview)
		}
		found = true
	}
	if !found {
		t.Fatalf("missing memory: %v", view)
	}
	edited := app.call(t, "update_task", fields{"task_id": task["id"], "agent_id": agent, "model": "small", "expected_agent_id": nil, "expected_model": "", "recurrent": true})
	if edited["agent_id"] != agent || edited["model"] != "small" || edited["recurrent"] != true {
		t.Fatal(edited)
	}
	app.fail(t, "update_task", fields{"task_id": task["id"], "agent_id": nil, "expected_agent_id": nil, "expected_model": ""}, "409")
	app.call(t, "update_task", fields{"task_id": task["id"], "agent_id": nil, "model": "", "expected_agent_id": agent, "expected_model": "small", "recurrent": false})
	app.call(t, "move_task", fields{"task_id": first["id"], "status": "in_progress"})
	move := fields{"task_id": task["id"], "status": "in_progress", "after_id": first["id"], "expected_status": "todo"}
	app.call(t, "move_task", move)
	app.fail(t, "move_task", move, "409")
	list := app.call(t, "list_tasks", fields{"workspace_id": ws, "compact": true, "status": []string{"in_progress"}})["items"].([]any)
	if len(list) != 2 || list[1].(fields)["id"] != task["id"] {
		t.Fatal(list)
	}
	snoozed := app.call(t, "snooze_task", fields{"task_id": task["id"], "until": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	if snoozed["snoozed_until"] == nil || snoozed["status"] != "todo" {
		t.Fatal(snoozed)
	}
	if restored := app.call(t, "reactivate_task", target); restored["status"] != "in_progress" {
		t.Fatal(restored)
	}

	for _, file := range []string{"notes.txt", "new.txt"} {
		if err := os.WriteFile(filepath.Join(tree, file), []byte("after\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	summary := app.call(t, "get_task_diff", fields{"task_id": task["id"], "limit": 1, "offset": 1, "summary": true})
	if len(summary["files"].([]any)) != 1 || len(summary["files"].([]any)[0].(fields)["hunks"].([]any)) != 0 || summary["totals"].(fields)["files"] != json.Number("2") {
		t.Fatal(summary)
	}
	filter := fields{"task_id": task["id"], "path": "notes.txt"}
	diff := app.call(t, "get_task_diff", filter)
	files := diff["files"].([]any)
	if len(files) != 1 || len(files[0].(fields)["hunks"].([]any)) == 0 {
		t.Fatal(diff)
	}
	file := files[0].(fields)
	contentArgs := fields{"task_id": task["id"], "path": "notes.txt", "version": file["reviewHash"], "base": diff["base"], "merge_base": diff["mergeBase"]}
	content := app.call(t, "get_diff_content", contentArgs)
	if content["oldText"] != "before\n" || content["newText"] != "after\n" {
		t.Fatal(content)
	}
	viewed := app.call(t, "set_diff_viewed", fields{"task_id": task["id"], "path": "notes.txt", "hash": file["hash"], "viewed": true})
	if viewed["ok"] != true || app.call(t, "get_task_diff", filter)["files"].([]any)[0].(fields)["viewed"] != true {
		t.Fatal("view state not persisted")
	}
	if err := os.WriteFile(filepath.Join(tree, "notes.txt"), []byte("changed again\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app.fail(t, "get_diff_content", contentArgs, "409")
	app.fail(t, "remove_task_worktree", target, "409")
	app.call(t, "remove_task_worktree", fields{"task_id": task["id"], "force": true})
	app.fail(t, "get_task_worktree", target, "404")
	if fresh := app.call(t, "create_task_worktree", target); fresh["worktree_path"] == nil {
		t.Fatal(fresh)
	}
}

func TestMCPArtifactLifecycle(t *testing.T) {
	app := newTestApp(t)
	const html = "<p>é!✅</p>"
	created := app.call(t, "publish_artifact", fields{"task_id": 0, "title": "Report", "html": html})
	id := created["id"]
	if shares := app.call(t, "list_artifact_shares", fields{"artifact_id": id}); len(shares["items"].([]any)) != 0 {
		t.Fatal("local publication created an internet share")
	}
	app.fail(t, "share_artifact", fields{"task_id": 0, "artifact_id": id, "revision": created["revision"], "confirm": true}, "sign in to your cloud server")
	renamed := app.call(t, "rename_artifact", fields{"task_id": 0, "artifact_id": id, "title": "New title"})
	if renamed["title"] != "New title" || renamed["revision"] != created["revision"] {
		t.Fatal(renamed)
	}
	args := fields{"artifact_id": id, "revision": created["revision"], "limit": 4}
	var text strings.Builder
	for i := 0; i < 10; i++ {
		part := app.call(t, "get_artifact_content", args)
		if part["encoding"] != "utf-8" {
			t.Fatal(part)
		}
		text.WriteString(part["content"].(string))
		if part["next_offset"] == nil {
			break
		}
		args["offset"] = part["next_offset"]
	}
	if text.String() != html {
		t.Fatalf("paged HTML = %q", text.String())
	}
	replaced := app.call(t, "publish_artifact", fields{"task_id": 0, "artifact_id": id, "html": "<p>New</p>"})
	if replaced["id"] != id || replaced["revision"] == created["revision"] || replaced["title"] != "New title" {
		t.Fatal(replaced)
	}
	list := app.call(t, "list_artifacts", fields{"task_id": 0})
	if len(list["items"].([]any)) != 1 {
		t.Fatal(list)
	}
	app.call(t, "delete_artifact", fields{"task_id": 0, "artifact_id": id})
	app.fail(t, "get_artifact_content", args, "404")
}

func TestMCPInteractiveTerminal(t *testing.T) {
	app := newTestApp(t)
	id := app.call(t, "start_shell", nil)["id"].(string)
	sessionArgs := fields{"session_id": id}
	renamed := app.call(t, "rename_session", fields{"session_id": id, "label": "Build"})
	if renamed["label"] != "Build" {
		t.Fatal(renamed)
	}
	app.call(t, "resize_session", fields{"session_id": id, "cols": 103, "rows": 35})
	app.call(t, "resize_session", fields{"session_id": id, "cols": 103, "rows": 35, "force_redraw": true})
	// The first write is deliberately incomplete. An automatic Enter here
	// would run two invalid commands and never produce the expected output.
	app.call(t, "send_session_keys", fields{"session_id": id, "keys": "printf 'marker-%s\\n' "})
	app.call(t, "send_session_keys", fields{"session_id": id, "keys": "here && stty size\r"})
	raw := fields{"session_id": id, "encoding": "utf-8"}
	deadline := time.Now().Add(4 * time.Second)
	for {
		out := app.call(t, "get_session_output", raw)["output"].(string)
		if strings.Contains(out, "marker-here") && strings.Contains(out, "35 103") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal did not run the combined command at the new size: %q", out)
		}
		time.Sleep(25 * time.Millisecond)
	}
	app.fail(t, "delete_session", sessionArgs, "409")
	app.call(t, "stop_session", sessionArgs)
	sess, _ := app.mgr.Get(id)
	select {
	case <-sess.Done():
	case <-time.After(8 * time.Second):
		t.Fatal("session did not exit")
	}
	if got := app.call(t, "get_session", sessionArgs); got["status"] != "exited" {
		t.Fatal(got)
	}
	app.fail(t, "resize_session", fields{"session_id": id, "cols": 80, "rows": 25}, "409")
	app.fail(t, "send_session_keys", fields{"session_id": id, "keys": "x"}, "409")
	app.call(t, "delete_session", sessionArgs)
	app.fail(t, "get_session", sessionArgs, "404")
	app.fail(t, "send_session_keys", fields{"session_id": id, "keys": "x"}, "404")
}

func TestMCPInboxAndRules(t *testing.T) {
	app := newTestApp(t)
	item, err := app.box.Create(t.Context(), inbox.Identity{TaskID: 0, SessionID: "s"}, inbox.Create{
		Key: "question", Abstract: "Review requested", Summary: "Review", Context: "Review this draft", Question: "Which wording?",
	})
	if err != nil {
		t.Fatal(err)
	}
	id := item.Question.ID
	read := func() fields { return app.call(t, "get_inbox_message", fields{"question_id": id}) }
	current := read()
	snooze := fields{"question_id": id, "revision": current["revision"], "until": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	app.call(t, "snooze_inbox_message", snooze)
	if got := app.call(t, "list_inbox", fields{"view": "snoozed"}); len(got["items"].([]any)) != 1 {
		t.Fatal(got)
	}
	snooze["revision"] = read()["revision"]
	snooze["until"] = nil
	app.call(t, "snooze_inbox_message", snooze)
	if got := app.call(t, "list_inbox", nil); len(got["items"].([]any)) != 1 {
		t.Fatal(got)
	}
	answer := fields{"question_id": id, "revision": 99, "answer": "The second"}
	if result := app.call(t, "answer_inbox_message", answer); result["outcome"] != "stale_revision" {
		t.Fatal(result)
	}
	answer["revision"] = read()["revision"]
	if result := app.call(t, "answer_inbox_message", answer); result["outcome"] != "accepted" || read()["answer"] != "The second" {
		t.Fatal(result)
	}
	if saved := read(); saved["answer_source"] != "mcp" || !strings.HasPrefix(saved["answer_session_id"].(string), "mcp:") {
		t.Fatal(saved)
	}

	cfg := app.call(t, "get_inbox_agent_config", nil)
	cfg["replies_paused"] = true
	cfg["rules"] = []fields{{"text": "Keep review requests in the Inbox", "enabled": false}}
	updated := app.call(t, "update_inbox_agent_config", cfg)
	if updated["revision"] == cfg["revision"] || updated["replies_paused"] != true {
		t.Fatal(updated)
	}
	app.fail(t, "update_inbox_agent_config", cfg, "409")
	sets := app.call(t, "list_notification_rules", nil)["items"].([]any)
	var rev any = 0
	if len(sets) > 0 {
		rev = sets[0].(fields)["revision"]
	}
	draft := fields{"base_revision": rev, "rules": []fields{{"enabled": true, "text": "Ask about build failures"}}}
	saved := app.call(t, "save_notification_rules", draft)
	if saved["id"] == nil || saved["revision"] == rev {
		t.Fatal(saved)
	}
	app.call(t, "get_notification_rules", fields{"rule_set_id": saved["id"]})
	app.fail(t, "save_notification_rules", draft, "409")
	// Each session can have only one pending completion.
	for _, sessionID := range []string{"s", "s2"} {
		_, err := app.box.Complete(t.Context(), inbox.Identity{SessionID: sessionID}, inbox.Create{Key: "done", Abstract: "Done", Summary: "Done", Context: "Verified"})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"get_inbox_catch_up", "list_task_completions", "list_notification_rules"} {
		args := fields{"limit": 1}
		if name == "list_task_completions" {
			args["task_id"] = 0
		}
		page := app.call(t, name, args)["items"].([]any)
		if len(page) != 1 {
			t.Fatalf("%s first page: %v", name, page)
		}
		if name != "list_notification_rules" {
			args["offset"] = 1
			second := app.call(t, name, args)["items"].([]any)
			if len(second) != 1 || second[0].(fields)["id"] == page[0].(fields)["id"] {
				t.Fatalf("%s second page: %v", name, second)
			}
		}
		args["offset"] = 100
		if got := app.call(t, name, args)["items"].([]any); len(got) != 0 {
			t.Fatalf("%s past end: %v", name, got)
		}
	}
}

func TestMCPConfiguration(t *testing.T) {
	app := newTestApp(t)
	app.call(t, "set_setting", fields{"key": "ide_editor", "value": "vscode"})
	app.call(t, "set_setting", fields{"key": "ide_ssh_host", "value": "home"})
	cfg := app.call(t, "get_settings", nil)
	editor := cfg["ide_editor"].(fields)
	if editor["value"] != "vscode" || editor["default"] != "auto" || editor["options"] == nil ||
		cfg["ide_ssh_host"].(fields)["value"] != "home" || cfg["ide_url_template"].(fields)["value"] != "" {
		t.Fatal(cfg)
	}
	app.call(t, "set_setting", fields{"key": "github_integration", "value": "off"})
	if cfg := app.call(t, "get_settings", nil); cfg["github_integration"].(fields)["value"] != "off" {
		t.Fatal(cfg)
	}
	for _, name := range []string{"list_workspaces", "list_agents", "list_agent_statuses", "list_projects", "list_tasks", "list_sessions", "list_artifacts", "get_global", "get_monitor", "get_activity", "get_automation_activity", "get_user_activity", "get_telegram", "get_update_status", "get_usage", "get_inbox_catch_up", "get_pending_check", "get_inbox_agent_usage", "list_notifications", "list_notification_sources", "get_notification_usage", "get_notification_status", "preview_notification_repair", "get_setup_status"} {
		t.Run(name, func(t *testing.T) {
			var args fields
			if name == "list_artifacts" {
				args = fields{"task_id": 0}
			}
			app.call(t, name, args)
		})
	}
	app.call(t, "import_sessions", fields{"sessions": []any{}, "complete_setup": true})
	if app.call(t, "get_setup_status", nil)["needed"] != false {
		t.Fatal("setup not completed")
	}
	scratch := t.TempDir()
	if config := app.call(t, "update_global", fields{"root_path": scratch}); config["root_path"] != scratch {
		t.Fatal(config)
	}
	app.call(t, "update_global", fields{"root_path": ""})
	ws := app.call(t, "create_workspace", fields{"name": "Sample"})["id"]
	profile := app.call(t, "save_monitor_profile", fields{"name": "Local monitor", "backend": "codex_cli", "executable": "codex"})
	app.call(t, "set_monitor_selection", fields{"workspace_id": ws, "profile_id": profile["id"]})
	app.fail(t, "delete_monitor_profile", fields{"profile_id": profile["id"]}, "409")
	app.call(t, "set_monitor_selection", fields{"workspace_id": ws, "profile_id": nil})
	app.call(t, "delete_monitor_profile", fields{"profile_id": profile["id"]})
	app.call(t, "delete_workspace", fields{"workspace_id": ws})
}

func TestMCPAgentAdministration(t *testing.T) {
	app := newTestApp(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	// No user-level client configs or actual provider commands are touched.
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\necho fixture-model\n"), 0700); err != nil {
		t.Fatal(err)
	}
	agy := `#!/bin/sh
case "$1" in
--version) echo 1.6.1 ;;
models) printf 'gemini-helium-low\tGemini Helium (Low)\n' ;;
*) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(agy), 0700); err != nil {
		t.Fatal(err)
	}
	app.call(t, "list_integrations", nil)
	for _, engine := range []string{"claude", "antigravity"} {
		for _, action := range []string{"enable", "repair", "remove"} {
			result := app.call(t, "manage_integration", fields{"engine": engine, "action": action})
			if result["enabled"] != (action != "remove") {
				t.Fatal(action, result)
			}
		}
	}
	google := app.call(t, "discover_agent_models", fields{"engine": "antigravity", "command": "agy"})["models"].([]any)
	if len(google) != 1 || google[0] != "gemini-helium-low" {
		t.Fatal(google)
	}
	models := app.call(t, "discover_agent_models", fields{"engine": "custom", "model_discovery_command": "claude"})["models"].([]any)
	if len(models) != 1 || models[0] != "fixture-model" {
		t.Fatal(models)
	}
	custom := app.call(t, "create_agent", fields{"name": "Custom", "command": "claude", "models": models, "model_argument": "--model {{model}}"})
	edit := fields{"agent_id": custom["id"], "name": "Updated"}
	if a := app.call(t, "update_agent", edit); a["name"] != edit["name"] {
		t.Fatal(a)
	}
	id := fields{"agent_id": custom["id"]}
	if a := app.call(t, "set_default_agent", id); a["is_default"] != true {
		t.Fatal(a)
	}
	app.call(t, "delete_agent", id)
}

func TestMCPNotificationBatchInput(t *testing.T) {
	app := newTestApp(t)
	if _, err := app.db.Exec(`INSERT INTO notification_batches(id,status,created_at,updated_at,processor_snapshot)
		VALUES('saved','completed',1,1,'{"tasks":[{"description":"original"}]}')`); err != nil {
		t.Fatal(err)
	}
	args := fields{"batch_id": "saved", "input": true}
	before := app.call(t, "get_notification_batch", args)
	if _, err := store.PackNextNotificationSnapshot(t.Context(), app.db, 0); err != nil {
		t.Fatal(err)
	}
	brief := app.call(t, "get_notification_batch", fields{"batch_id": "saved"})
	if !reflect.DeepEqual(brief["snapshot"], fields{}) {
		t.Fatal("input included without request")
	}
	after := app.call(t, "get_notification_batch", args)
	want := fields{"tasks": []any{fields{"description": "original"}}}
	if !reflect.DeepEqual(after["snapshot"], want) || !reflect.DeepEqual(before, after) {
		t.Fatal("MCP batch input changed", before, after)
	}
}

func TestMCPNotificationAdministration(t *testing.T) {
	app := newTestApp(t)
	cfg := app.call(t, "get_notification_config", nil)
	cfg["max_reads"] = 0
	saved := app.call(t, "update_notification_config", cfg)
	if saved["max_reads"] != json.Number("0") || saved["revision"] == cfg["revision"] {
		t.Fatal(saved)
	}
	app.fail(t, "update_notification_config", cfg, "409")
	app.fail(t, "process_notifications", nil, "409")
	source := app.call(t, "create_notification_source", fields{"name": "Reviews"})
	app.fail(t, "create_notification_source", fields{"name": "Duplicate"}, "400")
	id := source["id"]
	app.call(t, "update_notification_source", fields{"source_id": id, "enabled": false})
	list := app.call(t, "list_notification_sources", nil)["items"].([]any)
	if len(list) != 1 || list[0].(fields)["id"] != id || list[0].(fields)["enabled"] != false {
		t.Fatal(list)
	}
	app.call(t, "delete_notification_source", fields{"source_id": id})
	if got := app.call(t, "list_notification_sources", nil)["items"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestMCPWorktreeCleanupRevalidatesPreview(t *testing.T) {
	app := newTestApp(t)
	id := app.call(t, "create_project", fields{"repo_path": fixtureRepo(t)})["id"]
	for _, title := range []string{"Apple", "Pear", "Orange"} {
		task := app.call(t, "create_task", fields{"project_id": id, "title": title})
		app.call(t, "move_task", fields{"task_id": task["id"], "status": "done"})
	}
	preview := app.call(t, "preview_worktree_cleanup", fields{"include_unpushed": true})
	items := preview["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("expected 3 eligible worktrees, got %v", preview)
	}
	target := func(i int) fields { return fields{"task_id": items[i].(fields)["task_id"]} }
	for i := range items {
		app.call(t, "get_task_worktree", target(i))
	}
	reopened := target(1)
	reopened["status"] = "todo"
	app.call(t, "move_task", reopened)
	result := app.call(t, "clean_eligible_worktrees", fields{"targets": items[:2], "include_unpushed": true})
	if result["removed"] != json.Number("1") || result["skipped"] != json.Number("1") || result["done"] != true {
		t.Fatal(result)
	}
	app.fail(t, "get_task_worktree", target(0), "404")
	app.call(t, "get_task_worktree", target(1))
	app.call(t, "get_task_worktree", target(2))
}

// Run the actual GitHub handlers with an isolated gh command. The only Git
// remote points at the fixture itself. Review payloads go to a temporary file.
func TestMCPGitHubWorkflows(t *testing.T) {
	app := newTestApp(t)
	repo := fixtureRepo(t)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("remote", "add", "origin", repo)
	git("update-ref", "refs/pull/42/head", "HEAD")
	dir := t.TempDir()
	gh := filepath.Join(dir, "gh")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("FIXTURE_OID", git("rev-parse", "HEAD"))
	t.Setenv("REVIEW_FILE", filepath.Join(dir, "review.json"))
	const program = `#!/bin/sh
set -eu
case "$*" in
  'repo view acme/demo --json nameWithOwner') echo '{"nameWithOwner":"acme/demo"}' ;;
  'api --hostname github.com repos/acme/demo/issues/7') echo '{"number":7,"title":"Fix parser","body":"Details","html_url":"https://github.com/acme/demo/issues/7","state":"open"}' ;;
  'pr list '*'user-review-requested:'*) echo '[{"number":42,"title":"Parser","author":{"login":"dev"}}]' ;;
  'pr list '*'reviewed-by:'*) echo '[{"number":44,"title":"Docs","author":{"login":"dev"}}]' ;;
  'api --paginate --slurp repos/acme/demo/pulls?'*) echo '[[{"number":42,"title":"Parser","user":{"login":"dev"}}]]' ;;
  'pr view 42 -R acme/demo '*)
    printf '{"number":42,"title":"Parser","author":{"login":"dev"},"headRefOid":"%s","headRefName":"parser","baseRefName":"main","state":"OPEN","url":"https://github.com/acme/demo/pull/42"}\n' "$FIXTURE_OID" ;;
  'api repos/acme/demo/pulls/42/reviews --input - '*)
    cat > "$REVIEW_FILE"
    echo '{"id":23,"state":"COMMENTED"}' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(gh, []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	if path, err := exec.LookPath("gh"); path != gh || err != nil {
		t.Fatal("expected isolated fixture CLI", path, err)
	}
	id := app.call(t, "create_project", fields{"repo_path": repo})["id"]
	app.call(t, "update_project", fields{"project_id": id, "github_repo": "acme/demo"})
	issue := fields{"project_id": id, "issue_number": 7}
	if got := app.call(t, "get_issue", issue); got["title"] != "Fix parser" {
		t.Fatal(got)
	}
	task := app.call(t, "import_issue", issue)["task"].(fields)
	if task["worktree_path"] == nil || app.call(t, "import_issue", issue)["already_imported"] != true {
		t.Fatal("expected one provisioned task for the issue", task)
	}
	issues := app.call(t, "list_issues", fields{"project_id": id, "q": "7"})["issues"].([]any)
	if len(issues) != 1 || issues[0].(fields)["task_id"] != task["id"] {
		t.Fatal(issues)
	}
	project := fields{"project_id": id}
	for _, name := range []string{"list_pending_reviews", "list_recently_reviewed"} {
		if got := app.call(t, name, project)["items"].([]any); len(got) != 1 {
			t.Fatal(name, got)
		}
	}
	if got := app.call(t, "list_pull_requests", fields{"project_id": id, "scope": "open"})["prs"].([]any); len(got) != 1 {
		t.Fatal(got)
	}
	visibility := fields{"project_id": id, "pr_number": 42, "hidden": true}
	app.call(t, "set_pr_visibility", visibility)
	if got := app.call(t, "list_pending_reviews", project)["items"].([]any); len(got) != 0 {
		t.Fatal("hidden review still listed", got)
	}
	hidden := app.call(t, "list_pending_reviews", fields{"project_id": id, "include_hidden": true})["items"].([]any)
	if len(hidden) != 1 || hidden[0].(fields)["hidden"] != true {
		t.Fatal(hidden)
	}
	visibility["hidden"] = false
	app.call(t, "set_pr_visibility", visibility)
	review := fields{"project_id": id, "pr_number": 42}
	app.call(t, "get_pull_request", review)
	first := app.call(t, "open_review", review)["task"].(fields)
	second := app.call(t, "open_review", review)["task"].(fields)
	if first["id"] != second["id"] || first["worktree_path"] == nil {
		t.Fatal(first, second)
	}
	review["verdict"], review["body"] = "comment", "Review text"
	review["inline_comments"] = []fields{{"path": "notes.txt", "line": 1, "body": "Consider revising"}}
	if result := app.call(t, "post_pr_review", review); result["state"] != "COMMENTED" {
		t.Fatal(result)
	}
	data, err := os.ReadFile(os.Getenv("REVIEW_FILE"))
	var sent fields
	if err != nil || json.Unmarshal(data, &sent) != nil || sent["body"] != review["body"] || sent["event"] != "COMMENT" || sent["comments"].([]any)[0].(fields)["line"] != float64(1) {
		t.Fatal(string(data), err)
	}
}
