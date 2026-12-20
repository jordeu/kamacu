package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/api"
	"kamacu/internal/inbox"
	"kamacu/internal/session"
	"kamacu/internal/store"
	"kamacu/internal/tmux"
)

func TestMain(m *testing.M) {
	// Run the actual CLI when tests re-exec the current executable as
	// a session worker or an MCP stdio server.
	if len(os.Args) >= 2 && (os.Args[1] == "__session" || os.Args[1] == "mcp") {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestSessionRecoveryPrecedesInboxReconciliation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO projects(id,name,repo_path) VALUES(1,'Project',?)", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tasks(id,project_id,title,position,created_at,worktree_path) VALUES
		(1,1,'Live',0,'generation',?),(2,1,'Recycled',1,'new generation',?)`, dir, dir); err != nil {
		t.Fatal(err)
	}

	stub := filepath.Join(dir, "claude")
	if err := os.WriteFile(stub, []byte(`#!/bin/bash
stty -echo
echo 'Continue?'
while IFS= read -rt 30 reply; do echo "received $reply"; done
`), 0700); err != nil {
		t.Fatal(err)
	}
	before := session.NewManager()
	before.SetAgentConfig(session.AgentConfig{ClaudeBin: stub})
	if err := before.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	spawn := func(id int64) *session.Session {
		t.Helper()
		s, err := before.Spawn(session.SpawnOpts{TaskID: id, ProjectID: 1, Cwd: dir, TaskCreatedAt: "generation", Kind: session.KindAgent, AgentEngine: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	live, obsolete := spawn(1), spawn(2)
	deadline := time.Now().Add(4 * time.Second)
	for live.Observation().Screen != "Continue?" {
		if time.Now().After(deadline) {
			t.Fatal("agent never reached prompt")
		}
		time.Sleep(10 * time.Millisecond)
	}
	svc := inbox.New(db, inboxSessionLookup(before))
	obs := live.Observation()
	who := inbox.Identity{TaskID: 1, SessionID: live.Info().ID}
	input := inbox.Create{Key: "observer:test", Abstract: "Continue?", Summary: "Continue?", Context: "Agent asks whether to continue", Question: "Continue?"}
	original, err := svc.Observe(ctx, who, input, "question", "text", obs.Revision, obs.Input)
	if err != nil {
		t.Fatal(err)
	}
	svc.Close()
	before.DetachWorkers()

	after := session.NewManager()
	if err := after.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer after.DetachWorkers()
	defer after.StopForProject(1)
	if err := api.RecoverSessions(db, after); err != nil {
		t.Fatal(err)
	}
	if _, ok := after.Get(obsolete.Info().ID); ok {
		t.Fatal("recycled task inherited a worker")
	}
	recovered, ok := after.Get(who.SessionID)
	if !ok || len(after.List()) != 1 {
		t.Fatalf("restored sessions: %+v", after.List())
	}
	var conversation string
	if err := db.QueryRow("SELECT claude_session_id FROM tasks WHERE id=1").Scan(&conversation); err != nil || conversation != live.ClaudeSessionID() {
		t.Fatalf("did not repair interrupted launch: %s %v", conversation, err)
	}

	svc = inbox.New(db, inboxSessionLookup(after))
	defer svc.Close()
	if err := svc.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	again, err := svc.Observe(ctx, who, input, "question", "text", obs.Revision, obs.Input)
	if err != nil || again.Question.ID != original.Question.ID || again.Question.Status != "pending" {
		t.Fatalf("restored question: %+v %v", again, err)
	}
	respond := api.InboxTerminalRoutes(http.NewServeMux(), svc, "test", after, nil)
	result, err := respond(ctx, inbox.Response{ID: original.Question.ID, Revision: original.Question.Revision, Answer: "yes"}, nil)
	if err != nil || result.Question.Status != "answered" {
		t.Fatalf("reply: %+v %v", result, err)
	}
	deadline = time.Now().Add(4 * time.Second)
	for !strings.Contains(string(recovered.Snapshot()), "received \x1b[200~yes\x1b[201~") {
		if time.Now().After(deadline) {
			t.Fatalf("missing reply: %q", recovered.Snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if recovered.Observation().Input != 1 {
		t.Fatal("reply submitted more than once")
	}
}

func TestAssistantRecovery(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, ".claude"))
	path := filepath.Join(dir, "db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(db); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(dir, "claude")
	if err := os.WriteFile(cli, []byte(`#!/bin/bash
stty -echo
printf '❯ '
IFS= read -r line || exit 1
mkdir -p "$CLAUDE_CONFIG_DIR/projects/test"
printf 'turn\n' >> "$CLAUDE_CONFIG_DIR/projects/test/$2.jsonl"
printf '\n%s %s %s\n' "$1" "$2" "$line"
exec cat
`), 0700); err != nil {
		t.Fatal(err)
	}
	start := func(mgr *session.Manager, flag string) *session.Session {
		t.Helper()
		mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: cli})
		mux := http.NewServeMux()
		api.SessionRoutes(mux, mgr, db, tmux.Client{}, t.Context())
		req := httptest.NewRequest("POST", "/api/sessions", strings.NewReader(`{"scope":"assistant","kind":"agent"}`))
		resp := httptest.NewRecorder()
		mux.ServeHTTP(resp, req)
		if resp.Code != 201 || len(mgr.ListAssistant()) != 1 {
			t.Fatal(resp.Code, resp.Body)
		}
		info := mgr.ListAssistant()[0]
		s, _ := mgr.Get(info.ID)
		want := flag + " " + info.AssistantID + " /voice call"
		for deadline := time.Now().Add(2 * time.Second); !strings.Contains(string(s.Snapshot()), want); {
			if time.Now().After(deadline) {
				s.Stop()
				t.Fatalf("got %q, want %q", s.Snapshot(), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
		return s
	}
	before := session.NewManager()
	if err := before.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	s := start(before, "--session-id")
	id := s.Info().ID
	before.DetachWorkers()

	after := session.NewManager()
	if err := after.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	defer after.DetachWorkers()
	if err := api.RecoverSessions(db, after); err != nil {
		t.Fatal(err)
	}
	current, ok := after.Get(id)
	if !ok {
		t.Fatal("lost assistant worker")
	}
	defer current.Stop()
	after.StopAllForScope()
	after.StopAllForTask(0)
	if len(after.ListGlobal()) != 0 || len(after.ListAssistant()) != 1 || !current.Info().Assistant || current.Info().Status != session.StatusRunning {
		t.Fatalf("unexpected restored sessions: %+v", after.List())
	}
	if got := current.SendAssistantPrompt(t.Context(), []byte("/voice"), []byte("\r"), false); got != "not_ready" || current.Observation().Input != 1 {
		t.Fatal("replayed the launch prompt", got)
	}
	current.Stop()
	resumed := start(after, "--resume")
	defer resumed.Stop()
	if resumed.Info().AssistantID != current.Info().AssistantID || resumed.Info().ID == id || resumed.Observation().Input != 1 {
		t.Fatal("failed to resume the assistant conversation after restarting the server", resumed.Info())
	}
}
