package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"kamacu/internal/api"
	"kamacu/internal/projectcontext"
	"kamacu/internal/session"
	"kamacu/internal/settings"
	"kamacu/internal/store"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
)

func TestMCPSelectedContextReachesTaskAgents(t *testing.T) {
	ctx := t.Context()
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
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "main"}, {"-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	if _, err := db.Exec("INSERT INTO projects(id,name,repo_path) VALUES(7,'demo',?)", repo); err != nil {
		t.Fatal(err)
	}
	wtRoot := t.TempDir()
	if err := settings.Set(db, settings.KeyWorktreeBase, wtRoot); err != nil {
		t.Fatal(err)
	}
	f, err := projectcontext.New(home, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.PrepareExisting(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "memory.md"), []byte("Shared memory"), 0600); err != nil {
		t.Fatal(err)
	}
	mgr := session.NewManager()
	mux := http.NewServeMux()
	api.RoutesWithProjectContext(mux, db, worktree.NewService(wtRoot), mgr, tmux.Client{}, f)
	httpServer := httptest.NewServer(mux)
	defer httpServer.Close()
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	registerTaskTools(server, &bridge{base: httpServer.URL, client: httpServer.Client()})
	a, b := sdk.NewInMemoryTransports()
	ss, err := server.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := sdk.NewClient(&sdk.Implementation{Name: "caller", Version: "1"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(name string, args map[string]any, result any) {
		t.Helper()
		r, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || r.IsError {
			t.Fatal(name, r, err)
		}
		if err := json.Unmarshal([]byte(r.Content[0].(*sdk.TextContent).Text), result); err != nil {
			t.Fatal(err)
		}
	}
	var entries []projectcontext.Entry
	call("list_project_context", map[string]any{"project_id": 7}, &entries)
	var ids []string
	for _, e := range entries {
		if e.Kind == "memory" || e.Name == "find-project" {
			ids = append(ids, e.ID)
		}
	}
	if len(ids) != 2 {
		t.Fatal(entries)
	}
	script := filepath.Join(home, "agent")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
set -eu
cd "$KAMACU_PROJECT_CONTEXT"
{ pwd; find skills memory -type l | sort; } > "$CONTEXT_CAPTURE"
`), 0700); err != nil {
		t.Fatal(err)
	}
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: script, ProjectContext: func(id int64, engine string) (string, error) { return f.PrepareTask(ctx, db, id) }})
	seen := map[string]bool{}
	for i, selection := range [][]string{ids, {}} {
		var task api.Task
		call("create_task", map[string]any{"project_id": 7, "title": fmt.Sprintf("selection %d", i), "context": selection}, &task)
		if task.ContextError != nil || task.WorktreePath == nil {
			t.Fatalf("%+v", task)
		}
		output := filepath.Join(home, fmt.Sprint(i))
		t.Setenv("CONTEXT_CAPTURE", output)
		proc, err := mgr.Spawn(session.SpawnOpts{Kind: session.KindAgent, TaskID: task.ID, ProjectID: 7, Cwd: *task.WorktreePath, AgentEngine: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-proc.Done():
		case <-time.After(5 * time.Second):
			proc.Stop()
			t.Fatal("agent timed out")
		}
		data, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		dir, links, _ := strings.Cut(string(data), "\n")
		want := ""
		if i == 0 {
			want = "memory/global.md\nskills/find-project\n"
		}
		if seen[dir] || links != want {
			t.Fatalf("agent %d saw %q", task.ID, data)
		}
		seen[dir] = true
	}
}

func TestMCPDynamicContextReviewAndCreation(t *testing.T) {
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
	repo := t.TempDir()
	if _, err := db.Exec("INSERT INTO projects(id,name,repo_path,from_scratch) VALUES(7,'demo',?,1)", repo); err != nil {
		t.Fatal(err)
	}
	folders, err := projectcontext.New(home, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := folders.PrepareExisting(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(home, "skills", "storage")
	if err := os.MkdirAll(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("Review storage pricing"), 0600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	api.RoutesWithProjectContext(mux, db, worktree.NewService(t.TempDir()), session.NewManager(), tmux.Client{}, folders)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	client := func(ro bool) *sdk.ClientSession {
		s := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
		registerTaskTools(s, &bridge{base: srv.URL, client: srv.Client(), readOnly: ro})
		return connectTools(t, s, nil)
	}
	reader, writer := client(true), client(false)
	tools := catalog(t, reader)
	if tools["update_context_policy"] != nil || tools["set_recurring_task_context"] != nil || tools["preview_context_policy"] == nil {
		t.Fatal("incorrect reviewer tools")
	}
	call := func(cs *sdk.ClientSession, name string, args any, out any) {
		t.Helper()
		result, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if result.IsError || result.StructuredContent == nil {
			t.Fatal(name, result.Content[0])
		}
		if err := json.Unmarshal([]byte(result.Content[0].(*sdk.TextContent).Text), out); err != nil {
			t.Fatal(name, err)
		}
	}
	var inventory projectcontext.Inventory
	call(reader, "list_context_sources", map[string]any{"kind": "skill", "scope": "all"}, &inventory)
	if len(inventory.Items) != 3 {
		t.Fatal(inventory)
	}
	v := inventory.Items[2]
	var page projectcontext.SkillPage
	call(reader, "get_skill_source", map[string]any{"source_id": v.ID, "content_revision": v.ContentRevision}, &page)
	if page.Text != "Review storage pricing" {
		t.Fatal(page)
	}
	var policy projectcontext.Policy
	call(reader, "get_context_policy", map[string]any{"scope": "project", "owner_id": 7, "source_id": v.ID}, &policy)
	if len(policy.Coverage) != 1 || policy.Entries[0].Inclusion != "dynamic" {
		t.Fatal(policy)
	}
	edit := map[string]any{"scope": "project", "owner_id": 7, "expected_revision": policy.Revision, "enabled": true}
	var preview projectcontext.PolicyPreview
	call(reader, "preview_context_policy", edit, &preview)
	if preview.PreviewID == "" || len(preview.Affected) != 1 || preview.Affected[0].AfterCount != 2 {
		t.Fatal(preview)
	}
	edit["preview_id"] = preview.PreviewID
	call(writer, "update_context_policy", edit, &preview)
	var d projectcontext.Discovery
	call(reader, "list_project_context", map[string]any{"project_id": 7, "view": "dynamic"}, &d)
	if d.Mode != "dynamic" || len(d.Items) != 1 || d.Items[0].ID != v.ID {
		t.Fatal(d)
	}
	var task api.Task
	call(writer, "create_task", map[string]any{"project_id": 7, "title": "Review", "context_revision": d.Revision, "dynamic_context": []string{v.ID}}, &task)
	if task.ContextSummary == nil || task.ContextSummary.Route != "mcp" || task.ContextSummary.SelectedCount != 1 {
		t.Fatal(task)
	}
	var view projectcontext.TaskView
	call(reader, "get_task_context", map[string]any{"task_id": task.ID}, &view)
	if len(view.Entries) != 3 || view.Entries[2].SourceID != v.ID || view.Entries[2].Inclusion != "dynamic" || !view.Entries[2].Available {
		t.Fatal(view)
	}
	worker, err := NewNotificationClient(t.Context(), srv.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	raw, err := worker.Call(t.Context(), "create_task", json.RawMessage(`{"project_id":7,"title":"Investigation"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(raw), &task); err != nil {
		t.Fatal(err)
	}
	if task.ContextSummary.Route != "notification" || task.ContextSummary.SelectedCount != 0 || task.ContextSummary.AlwaysCount != 2 {
		t.Fatal(raw)
	}
}
