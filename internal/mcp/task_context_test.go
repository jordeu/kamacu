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
