package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamacu/internal/api"
	"kamacu/internal/inbox"
	"kamacu/internal/session"
	"kamacu/internal/store"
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
