package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"kamacu/internal/session"
	"kamacu/internal/settings"
	"kamacu/internal/store"
	"kamacu/internal/tmux"
	"kamacu/internal/worktree"
)

// newSessionServer starts an httptest server with only the session routes
// registered, backed by a real Manager (bash spawns are cheap). All spawned
// sessions are stopped on cleanup.
func newSessionServer(t *testing.T) (*httptest.Server, *session.Manager) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	mgr := session.NewManager()
	mux := http.NewServeMux()
	SessionRoutes(mux, mgr, db, tmux.Client{})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		for _, info := range mgr.List() {
			if s, ok := mgr.Get(info.ID); ok {
				s.Stop()
			}
		}
	})
	return srv, mgr
}

// exitSession drives a session to exit and waits for it.
func exitSession(t *testing.T, sess *session.Session) {
	t.Helper()
	if err := sess.WriteInput([]byte("exit\n")); err != nil {
		t.Fatalf("write exit: %v", err)
	}
	select {
	case <-sess.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("session did not exit within 10s")
	}
}

// newTaskSessionServer wires task routes AND session routes over one DB +
// worktree service + manager, for the task-scoped session surface (TERM-04).
func newTaskSessionServer(t *testing.T) (*httptest.Server, *session.Manager) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	wtDir := t.TempDir()
	// Phase 6: provisioning reads worktree_base at use — seed the temp dir.
	if err := settings.Set(db, settings.KeyWorktreeBase, wtDir); err != nil {
		t.Fatalf("seed worktree_base: %v", err)
	}
	wt := worktree.NewService(wtDir)
	mgr := session.NewManager()
	mux := http.NewServeMux()
	Routes(mux, db, wt, mgr, tmux.Client{})
	SessionRoutes(mux, mgr, db, tmux.Client{})
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.Close()
		for _, info := range mgr.List() {
			if s, ok := mgr.Get(info.ID); ok {
				s.Stop()
			}
		}
		db.Close()
	})
	return srv, mgr
}

// worktreeTask creates a project on a healthy repo plus a provisioned task,
// returning (taskID, worktreePath).
func worktreeTask(t *testing.T, srv *httptest.Server, title string) (int64, string) {
	t.Helper()
	pid := createProject(t, srv, gitRepoWithCommit(t))
	body := createTask(t, srv, pid, title)
	id := taskID(t, body)
	wtPath, _ := body["worktree_path"].(string)
	if wtPath == "" {
		t.Fatalf("task provisioning failed: %v", body)
	}
	return id, wtPath
}

func TestSessionCreateEmptyBodyDevRouteUnchanged(t *testing.T) {
	srv, _ := newTaskSessionServer(t)

	// The /terminal dev route POSTs with NO body — must keep working.
	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("empty-body create: status = %d, want 201; body=%v", status, body)
	}
	if body["label"] != "bash #1" {
		t.Errorf("label = %q, want %q (dev counter unchanged)", body["label"], "bash #1")
	}
	if _, present := body["taskId"]; present {
		t.Errorf("taskId present on dev session JSON: %v — must be omitted", body["taskId"])
	}
}

func TestSessionSpawnInTaskWorktree(t *testing.T) {
	srv, mgr := newTaskSessionServer(t)
	id, wtPath := worktreeTask(t, srv, "Tabbed Work")

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id})
	if status != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%v", status, body)
	}
	if body["taskId"] != float64(id) {
		t.Errorf("taskId = %v, want %d", body["taskId"], id)
	}
	if body["label"] != "Bash 1" {
		t.Errorf("label = %q, want %q (per-task counter)", body["label"], "Bash 1")
	}

	// Behavioral cwd proof: the shell expands $PWD to the worktree path; the
	// echoed command text only ever contains the literal "$PWD", so a marker
	// match can't be satisfied by input echo.
	sid, _ := body["id"].(string)
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatalf("session %q not in manager", sid)
	}
	if err := sess.WriteInput([]byte("echo \"mark:$PWD\"\n")); err != nil {
		t.Fatalf("write input: %v", err)
	}
	want := []byte("mark:" + wtPath)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if bytes.Contains(sess.Snapshot(), want) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("shell cwd is not the worktree: %q never appeared in output:\n%s", want, sess.Snapshot())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestSessionSpawnTaskValidation(t *testing.T) {
	srv, _ := newTaskSessionServer(t)

	// Unknown task → 404.
	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": 424242})
	if status != http.StatusNotFound {
		t.Fatalf("unknown task: status = %d, want 404; body=%v", status, body)
	}
	if body["error"] != "task not found" {
		t.Errorf("error = %q, want %q", body["error"], "task not found")
	}

	// Task with NULL worktree_path → 409 (D-30 server side).
	pid := createBrokenProject(t, srv)
	id := taskID(t, createTask(t, srv, pid, "Treeless"))
	status, body = doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id})
	if status != http.StatusConflict {
		t.Fatalf("no worktree: status = %d, want 409; body=%v", status, body)
	}
	if body["error"] != "task has no worktree" {
		t.Errorf("error = %q, want %q", body["error"], "task has no worktree")
	}
}

func TestSessionListTaskFilter(t *testing.T) {
	srv, mgr := newTaskSessionServer(t)
	id, _ := worktreeTask(t, srv, "Filtered")

	// One dev session + two task sessions.
	if status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil); status != http.StatusCreated {
		t.Fatalf("dev spawn: status = %d; body=%v", status, body)
	}
	var taskSessionIDs []string
	for i := 0; i < 2; i++ {
		status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id})
		if status != http.StatusCreated {
			t.Fatalf("task spawn %d: status = %d; body=%v", i, status, body)
		}
		taskSessionIDs = append(taskSessionIDs, body["id"].(string))
	}

	// Filtered list → exactly the task's sessions.
	status, list := doJSONList(t, fmt.Sprintf("%s/api/sessions?task_id=%d", srv.URL, id))
	if status != http.StatusOK {
		t.Fatalf("filtered list: status = %d, want 200", status)
	}
	if len(list) != 2 {
		t.Fatalf("filtered len = %d, want 2: %v", len(list), list)
	}
	for _, item := range list {
		if item["taskId"] != float64(id) {
			t.Errorf("filtered item taskId = %v, want %d", item["taskId"], id)
		}
	}

	// Exited task sessions stay in the filtered list (exited-ghost handling
	// is client-side per D-28).
	sess, ok := mgr.Get(taskSessionIDs[0])
	if !ok {
		t.Fatalf("session %q not in manager", taskSessionIDs[0])
	}
	exitSession(t, sess)
	_, list = doJSONList(t, fmt.Sprintf("%s/api/sessions?task_id=%d", srv.URL, id))
	if len(list) != 2 {
		t.Errorf("filtered len after exit = %d, want 2 (exited included)", len(list))
	}

	// Unfiltered list → everything.
	status, list = doJSONList(t, srv.URL+"/api/sessions")
	if status != http.StatusOK {
		t.Fatalf("unfiltered list: status = %d, want 200", status)
	}
	if len(list) != 3 {
		t.Errorf("unfiltered len = %d, want 3", len(list))
	}

	// Non-integer task_id → 400.
	status, body := doJSON(t, "GET", srv.URL+"/api/sessions?task_id=abc", nil)
	if status != http.StatusBadRequest {
		t.Fatalf("bad task_id: status = %d, want 400; body=%v", status, body)
	}
	if body["error"] != "invalid task_id" {
		t.Errorf("error = %q, want %q", body["error"], "invalid task_id")
	}

	// Empty filtered result is JSON [] — never null.
	resp, err := http.Get(srv.URL + "/api/sessions?task_id=999999")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if got := strings.TrimSpace(string(raw)); got != "[]" {
		t.Errorf("empty filtered body = %q, want %q", got, "[]")
	}
}

// newResumeServer wires the session routes (with an injected globRoot) +
// task/worktree routes over one DB and a manager whose ClaudeBin points at the
// committed testdata/fake-claude stub. FAKE_CLAUDE_ARGS_FILE is set so each
// agent spawn records its argv (D-52 inherit-all env), and globRoot is a temp
// dir the caller seeds with transcript fixtures. Returns the server, manager,
// db, the injected globRoot, and the argv file path.
func newResumeServer(t *testing.T) (*httptest.Server, *session.Manager, *sql.DB, string, string) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	wtDir := t.TempDir()
	// Phase 6: provisioning reads worktree_base at use — seed the temp dir.
	if err := settings.Set(db, settings.KeyWorktreeBase, wtDir); err != nil {
		t.Fatalf("seed worktree_base: %v", err)
	}
	wt := worktree.NewService(wtDir)
	mgr := session.NewManager()
	mgr.SetAgentConfig(session.AgentConfig{
		BaseURL:   "http://127.0.0.1:7333",
		Token:     testHookToken,
		ClaudeBin: testdataFakeClaude(t),
	})
	globRoot := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "args")
	// Agents inherit the test process env (D-52) — point the stub's recorder
	// at our file. t.Setenv restores it on cleanup.
	t.Setenv("FAKE_CLAUDE_ARGS_FILE", argsFile)

	mux := http.NewServeMux()
	Routes(mux, db, wt, mgr, tmux.Client{}) // includes SettingsRoutes — spawn tests PUT settings
	// Session routes with the injected glob root (SessionRoutes signature is
	// unchanged in production; tests construct the handler directly).
	s := &sessionHandlers{mgr: mgr, db: db, globRoot: globRoot}
	mux.HandleFunc("GET /api/sessions", s.list)
	mux.HandleFunc("POST /api/sessions", s.create)
	mux.HandleFunc("POST /api/sessions/{id}/stop", s.stop)
	mux.HandleFunc("DELETE /api/sessions/{id}", s.delete)
	AgentRoutes(mux, mgr, db)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.Close()
		for _, info := range mgr.List() {
			if sess, ok := mgr.Get(info.ID); ok {
				sess.Stop()
			}
		}
		db.Close()
	})
	return srv, mgr, db, globRoot, argsFile
}

// seedTranscript writes globRoot/-home-x-wt/<csid>.jsonl so transcriptExists
// hits.
func seedTranscript(t *testing.T, globRoot, csid string) {
	t.Helper()
	dir := filepath.Join(globRoot, "-home-x-wt")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir transcript dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, csid+".jsonl"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("write transcript fixture: %v", err)
	}
}

// readArgv polls the argv file (≤3s) and returns the recorded args.
func readArgv(t *testing.T, argsFile string) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if b, err := os.ReadFile(argsFile); err == nil && len(b) > 0 {
			return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		}
		if time.Now().After(deadline) {
			t.Fatalf("stub never recorded argv at %s", argsFile)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestSessionResumeArgvAndPersistence: a resume request on a task with a
// worktree + stored claude_session_id + transcript spawns claude --resume
// <stored id> and leaves tasks.claude_session_id unchanged (the UPDATE
// rewrites the same value).
func TestSessionResumeArgvAndPersistence(t *testing.T) {
	srv, _, db, globRoot, argsFile := newResumeServer(t)
	id, _ := worktreeTask(t, srv, "Resume Me")

	stored := uuid.NewString()
	setTaskClaudeSession(t, db, id, stored)
	seedTranscript(t, globRoot, stored)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent", "resume": true})
	if status != http.StatusCreated {
		t.Fatalf("resume: status = %d, want 201; body=%v", status, body)
	}

	args := readArgv(t, argsFile)
	if len(args) < 2 || args[0] != "--resume" {
		t.Fatalf("argv[0] = %v, want --resume; argv=%v", args, args)
	}
	if args[1] != stored {
		t.Errorf("argv[1] = %q, want the STORED uuid %q", args[1], stored)
	}

	after := claudeSessionIDFor(t, db, id)
	if !after.Valid || after.String != stored {
		t.Errorf("claude_session_id = %v after resume, want unchanged %q", after, stored)
	}
}

// TestSessionResumeNoSession: resume with a NULL claude_session_id, or a
// stored id whose transcript is missing, both return 409 "no session to
// resume".
func TestSessionResumeNoSession(t *testing.T) {
	srv, _, db, globRoot, _ := newResumeServer(t)

	// (a) NULL claude_session_id.
	id, _ := worktreeTask(t, srv, "No Stored Id")
	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent", "resume": true})
	if status != http.StatusConflict {
		t.Fatalf("resume NULL id: status = %d, want 409; body=%v", status, body)
	}
	if body["error"] != "no session to resume" {
		t.Errorf("error = %q, want %q", body["error"], "no session to resume")
	}

	// (b) Stored id but NO transcript fixture.
	id2, _ := worktreeTask(t, srv, "No Transcript")
	setTaskClaudeSession(t, db, id2, uuid.NewString())
	_ = globRoot // intentionally not seeded
	status, body = doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id2, "kind": "agent", "resume": true})
	if status != http.StatusConflict {
		t.Fatalf("resume no transcript: status = %d, want 409; body=%v", status, body)
	}
	if body["error"] != "no session to resume" {
		t.Errorf("error = %q, want %q", body["error"], "no session to resume")
	}
}

// TestSessionResumeGoesThroughOnePerTaskGate: resume while an agent already
// runs for the task hits the existing one-agent-per-task 409 BEFORE resume
// validation (D-67 never-two-PTYs).
func TestSessionResumeGoesThroughOnePerTaskGate(t *testing.T) {
	srv, _, db, globRoot, _ := newResumeServer(t)
	id, _ := worktreeTask(t, srv, "Already Running")

	// Fresh spawn occupies the one-agent slot and persists a stored id.
	if status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent"}); status != http.StatusCreated {
		t.Fatalf("first spawn: status = %d; body=%v", status, body)
	}
	stored := claudeSessionIDFor(t, db, id)
	if !stored.Valid {
		t.Fatal("claude_session_id NULL after first spawn")
	}
	seedTranscript(t, globRoot, stored.String) // resume would otherwise be valid — prove the gate fires first

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent", "resume": true})
	if status != http.StatusConflict {
		t.Fatalf("resume while running: status = %d, want 409; body=%v", status, body)
	}
	if body["error"] != "agent session already running" {
		t.Errorf("error = %q, want %q (gate before resume validation)", body["error"], "agent session already running")
	}
}

// TestSessionResumeRequiresAgentKind: {"resume":true} with kind "" or "bash"
// is a 400 "resume requires kind agent".
func TestSessionResumeRequiresAgentKind(t *testing.T) {
	srv, _, _, _, _ := newResumeServer(t)
	id, _ := worktreeTask(t, srv, "Wrong Kind")

	for _, kind := range []any{nil, "bash"} {
		req := map[string]any{"task_id": id, "resume": true}
		if kind != nil {
			req["kind"] = kind
		}
		status, body := doJSON(t, "POST", srv.URL+"/api/sessions", req)
		if status != http.StatusBadRequest {
			t.Fatalf("resume kind=%v: status = %d, want 400; body=%v", kind, status, body)
		}
		if body["error"] != "resume requires kind agent" {
			t.Errorf("kind=%v error = %q, want %q", kind, body["error"], "resume requires kind agent")
		}
	}
}

// TestSessionFreshSpawnUnchangedByResumeField: a fresh agent spawn (resume
// absent) still 201s with a NEW uuid persisted — the regression guard.
func TestSessionFreshSpawnUnchangedByResumeField(t *testing.T) {
	srv, _, db, _, argsFile := newResumeServer(t)
	id, _ := worktreeTask(t, srv, "Fresh Spawn")

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent"})
	if status != http.StatusCreated {
		t.Fatalf("fresh spawn: status = %d, want 201; body=%v", status, body)
	}
	args := readArgv(t, argsFile)
	if len(args) < 2 || args[0] != "--session-id" {
		t.Fatalf("fresh argv[0] = %v, want --session-id; argv=%v", args, args)
	}
	if _, err := uuid.Parse(args[1]); err != nil {
		t.Errorf("fresh argv[1] = %q is not a uuid: %v", args[1], err)
	}
	persisted := claudeSessionIDFor(t, db, id)
	if !persisted.Valid || persisted.String != args[1] {
		t.Errorf("persisted claude_session_id = %v, want the minted uuid %q", persisted, args[1])
	}
}

// TestSessionAgentDefaultExtraParamsInArgv: with NO settings rows stored, an
// agent spawn carries the default --dangerously-skip-permissions AFTER the
// fixed flags (AGENT-01/02 default-on — the deliberate D-51 reversal).
func TestSessionAgentDefaultExtraParamsInArgv(t *testing.T) {
	srv, _, db, _, argsFile := newResumeServer(t)
	id, _ := worktreeTask(t, srv, "Default Extras")
	// M001 gate follow-up: extras now come from the agent row; populate the
	// default via the BackfillAgentExtraParams startup hook before spawning.
	if err := BackfillAgentExtraParams(db); err != nil {
		t.Fatalf("BackfillAgentExtraParams: %v", err)
	}

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent"})
	if status != http.StatusCreated {
		t.Fatalf("agent spawn: status = %d, want 201; body=%v", status, body)
	}

	args := readArgv(t, argsFile)
	if len(args) != 3 {
		t.Fatalf("argv = %q, want 3 args (--session-id <uuid> --dangerously-skip-permissions)", args)
	}
	if args[2] != "--dangerously-skip-permissions" {
		t.Errorf("argv[2] = %q, want the default extra param after the fixed flags", args[2])
	}
}

// TestSessionAgentExtraParamsRemovable: PUT "" for agent_extra_params, then
// spawn — the NEXT spawn has zero extras with no restart (AGENT-02
// removability + SET-03 next-spawn semantics; Pitfall 1: stored "" is a real
// value, never re-defaulted).
func TestSessionAgentExtraParamsRemovable(t *testing.T) {
	srv, _, db, _, argsFile := newResumeServer(t)
	id, _ := worktreeTask(t, srv, "No Extras")
	// Populate the default first (production startup path), then clear it via
	// the agent edit dialog (PATCH the claude seed extra_params to "").
	if err := BackfillAgentExtraParams(db); err != nil {
		t.Fatalf("BackfillAgentExtraParams: %v", err)
	}
	status, body := doJSON(t, "PATCH", srv.URL+"/api/agents/1", map[string]any{"extra_params": ""})
	if status != http.StatusOK {
		t.Fatalf("PATCH agent extra_params \"\": status = %d, want 200; body=%v", status, body)
	}

	status, body = doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent"})
	if status != http.StatusCreated {
		t.Fatalf("agent spawn: status = %d, want 201; body=%v", status, body)
	}

	args := readArgv(t, argsFile)
	if len(args) != 2 {
		t.Fatalf("argv = %q, want exactly 2 args — stored \"\" must yield zero extras", args)
	}
	for _, a := range args {
		if a == "--dangerously-skip-permissions" {
			t.Errorf("argv still carries --dangerously-skip-permissions after the flag was removed: %q", args)
		}
	}
}

// TestSessionAgentResumeCarriesExtraParams: a resume spawn appends the same
// settings extras — AGENT-01 covers EVERY claude spawn, not just fresh ones.
func TestSessionAgentResumeCarriesExtraParams(t *testing.T) {
	srv, _, db, globRoot, argsFile := newResumeServer(t)
	id, _ := worktreeTask(t, srv, "Resume Extras")
	// M001 gate follow-up: extras now come from the agent row; populate the
	// default via the startup hook before resuming.
	if err := BackfillAgentExtraParams(db); err != nil {
		t.Fatalf("BackfillAgentExtraParams: %v", err)
	}

	stored := uuid.NewString()
	setTaskClaudeSession(t, db, id, stored)
	seedTranscript(t, globRoot, stored)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent", "resume": true})
	if status != http.StatusCreated {
		t.Fatalf("resume spawn: status = %d, want 201; body=%v", status, body)
	}

	args := readArgv(t, argsFile)
	if len(args) != 3 {
		t.Fatalf("argv = %q, want 3 args (--resume <uuid> --dangerously-skip-permissions)", args)
	}
	if args[0] != "--resume" || args[1] != stored {
		t.Errorf("argv[0:2] = %q, want [--resume %s]", args[:2], stored)
	}
	if args[2] != "--dangerously-skip-permissions" {
		t.Errorf("argv[2] = %q, want the extra param on the resume spawn too", args[2])
	}
}

// TestSessionBashShellReadAtUse: the handler reads the shell setting from the
// DB at every spawn (SET-03). A hand-corrupted row (raw INSERT bypassing Set's
// validation) fails the spawn cleanly; fixing the row makes the very next
// spawn succeed — no restart, no caching.
func TestSessionBashShellReadAtUse(t *testing.T) {
	srv, _, db, _, _ := newResumeServer(t)

	if _, err := db.Exec(`INSERT INTO settings(key, value) VALUES('shell', 'no-such-shell-xyz')`); err != nil {
		t.Fatalf("raw settings insert: %v", err)
	}
	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusInternalServerError {
		t.Fatalf("bash spawn with broken shell: status = %d, want 500; body=%v", status, body)
	}
	if body["error"] != "couldn't start a session" {
		t.Errorf("error = %q, want %q", body["error"], "couldn't start a session")
	}

	if _, err := db.Exec(`UPDATE settings SET value = 'bash' WHERE key = 'shell'`); err != nil {
		t.Fatalf("settings update: %v", err)
	}
	status, body = doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("bash spawn after fixing shell: status = %d, want 201 (read-at-use, no restart); body=%v", status, body)
	}
}

// ---------------------------------------------------------------------------
// tmux-backed spawns (Phase 8, plan 04): TMUX-02 mint-and-persist names,
// TMUX-04 ×-kill at the HTTP layer, D-77 wire audit, D-84 honest error,
// dev-route rejection.
// ---------------------------------------------------------------------------

// newTmuxSessionServer wires task routes AND session routes over one DB +
// worktree service + Manager with the given tmux client installed, returning
// the db for tmux_sessions assertions. Mirrors newTaskSessionServer.
func newTmuxSessionServer(t *testing.T, c tmux.Client) (*httptest.Server, *session.Manager, *sql.DB) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	wtDir := t.TempDir()
	if err := settings.Set(db, settings.KeyWorktreeBase, wtDir); err != nil {
		t.Fatalf("seed worktree_base: %v", err)
	}
	wt := worktree.NewService(wtDir)
	mgr := session.NewManager()
	mgr.SetTmuxClient(c)
	mux := http.NewServeMux()
	// Thread the SAME tmux client through Routes so task-delete can kill the
	// task's tmux sessions (D-93), mirroring production's single hoisted client.
	Routes(mux, db, wt, mgr, c)
	SessionRoutes(mux, mgr, db, c)
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		srv.Close()
		for _, info := range mgr.List() {
			if s, ok := mgr.Get(info.ID); ok {
				s.Stop()
			}
		}
		db.Close()
	})
	return srv, mgr, db
}

// awaitHasSession polls the tmux client until the named session's liveness
// matches want — new-session under the PTY needs a beat to start the server.
func awaitHasSession(t *testing.T, c tmux.Client, name string, want bool) {
	t.Helper()
	// 20s budgets the D-14 stop path (SIGTERM → 5s grace → SIGKILL) plus
	// tmux server teardown under host load (deferred item 4 class).
	deadline := time.Now().Add(20 * time.Second)
	for {
		alive, err := c.HasSession(context.Background(), name)
		if err == nil && alive == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("HasSession(%q) never became %v (last: alive=%v err=%v)", name, want, alive, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestSessionTmuxSpawnHappyPath is TMUX-02 + TMUX-04 at the HTTP layer: with
// shell=tmux stored, task spawns mint kamacu-<task>-<n> from tmux_sessions,
// the wire payload stays tmux-free (D-77), stopping via the session kills the
// tmux session end-to-end. Skips when tmux is not installed (the setting
// itself could not have been stored without it).
func TestSessionTmuxSpawnHappyPath(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	// Per-test socket + kill-server cleanup registered BEFORE any spawn, so
	// the server dies after the harness session-stop cleanup runs (LIFO).
	c := tmux.Client{Socket: fmt.Sprintf("ktest-api-%d", os.Getpid()), ConfPath: "/dev/null"}
	t.Cleanup(func() { _ = c.KillServer(context.Background()) })
	srv, mgr, db := newTmuxSessionServer(t, c)
	id, _ := worktreeTask(t, srv, "Durable Tab")

	// Valid via Set because tmux IS on PATH (AllowedShells re-validates).
	if err := settings.Set(db, settings.KeyShell, "tmux"); err != nil {
		t.Fatalf("set shell=tmux: %v", err)
	}

	// Raw POST so the D-77 wire audit sees the exact bytes on the wire.
	resp, err := http.Post(srv.URL+"/api/sessions", "application/json",
		strings.NewReader(fmt.Sprintf(`{"task_id":%d}`, id)))
	if err != nil {
		t.Fatalf("POST /api/sessions: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", resp.StatusCode, raw)
	}
	if bytes.Contains(bytes.ToLower(raw), []byte("tmux")) {
		t.Errorf("D-77 violation: response body mentions tmux: %s", raw)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode response: %v\n%s", err, raw)
	}
	if body["kind"] != "bash" {
		t.Errorf("kind = %q, want %q (indistinguishable from a plain bash tab)", body["kind"], "bash")
	}
	if body["label"] != "Bash 1" {
		t.Errorf("label = %q, want %q", body["label"], "Bash 1")
	}

	// One persisted row: task_id=T, n=1, name=kamacu-<T>-1, label back-filled.
	name1 := fmt.Sprintf("kamacu-%d-1", id)
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tmux_sessions`).Scan(&count); err != nil {
		t.Fatalf("count tmux_sessions: %v", err)
	}
	if count != 1 {
		t.Fatalf("tmux_sessions rows = %d, want 1", count)
	}
	var gotTask, gotN int64
	var gotName, gotLabel string
	if err := db.QueryRow(`SELECT task_id, n, name, label FROM tmux_sessions`).Scan(&gotTask, &gotN, &gotName, &gotLabel); err != nil {
		t.Fatalf("read tmux_sessions row: %v", err)
	}
	if gotTask != id || gotN != 1 || gotName != name1 {
		t.Errorf("row = (task_id=%d n=%d name=%q), want (task_id=%d n=1 name=%q)", gotTask, gotN, gotName, id, name1)
	}
	if gotLabel != "Bash 1" {
		t.Errorf("label = %q, want %q (warn-only back-fill)", gotLabel, "Bash 1")
	}
	awaitHasSession(t, c, name1, true)

	// A second POST mints n=2 from the DB.
	status, body2 := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id})
	if status != http.StatusCreated {
		t.Fatalf("second spawn: status = %d, want 201; body=%v", status, body2)
	}
	if body2["label"] != "Bash 2" {
		t.Errorf("second label = %q, want %q", body2["label"], "Bash 2")
	}
	name2 := fmt.Sprintf("kamacu-%d-2", id)
	var name2Count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tmux_sessions WHERE name = ?`, name2).Scan(&name2Count); err != nil {
		t.Fatalf("count name2: %v", err)
	}
	if name2Count != 1 {
		t.Errorf("tmux_sessions rows for %q = %d, want 1", name2, name2Count)
	}
	awaitHasSession(t, c, name2, true)

	// TMUX-04 at the HTTP layer: stopping the sessions kills the tmux
	// sessions themselves — has-session must say dead, not just the client.
	for _, b := range []map[string]any{body, body2} {
		sess, ok := mgr.Get(b["id"].(string))
		if !ok {
			t.Fatalf("session %v not in manager", b["id"])
		}
		sess.Stop()
	}
	awaitHasSession(t, c, name1, false)
	awaitHasSession(t, c, name2, false)
}

// TestSessionTmuxReattach is TMUX-05 / D-88 at the HTTP layer: a persisted
// tmux_sessions row whose tmux session survived a restart reattaches by name
// (new-session -A attach-or-create) without minting a duplicate row, returning
// a REAL in-memory session the WS handler can attach to. Skip-guarded on tmux
// availability following the existing convention.
func TestSessionTmuxReattach(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	c := tmux.Client{Socket: fmt.Sprintf("ktest-reattach-%d", os.Getpid()), ConfPath: "/dev/null"}
	t.Cleanup(func() { _ = c.KillServer(context.Background()) })
	srv, mgr, db := newTmuxSessionServer(t, c)
	id, wtPath := worktreeTask(t, srv, "Survivor Tab")

	// Simulate the post-restart state: a persisted row plus a still-running
	// tmux session under that exact name (the survivor), but NO in-memory
	// session — exactly what reconcile would surface as orphaned.
	name := fmt.Sprintf("kangent-%d-1", id)
	if _, err := db.Exec(`INSERT INTO tmux_sessions (task_id, n, name, label) VALUES (?, 1, ?, 'Bash 1')`, id, name); err != nil {
		t.Fatalf("seed tmux_sessions row: %v", err)
	}
	// Detached create so the session outlives this command (the "survivor").
	detach := append(c.BaseArgs(), "new-session", "-d", "-s", name, "-c", wtPath)
	if err := exec.Command("tmux", detach...).Run(); err != nil {
		t.Fatalf("seed surviving tmux session: %v", err)
	}
	awaitHasSession(t, c, name, true)

	// The reattach POST reuses the persisted name; no new row is minted.
	status, body := doJSON(t, "POST", srv.URL+"/api/sessions",
		map[string]any{"task_id": id, "reattach_tmux_name": name})
	if status != http.StatusCreated {
		t.Fatalf("reattach: status = %d, want 201; body=%v", status, body)
	}
	if body["kind"] != "bash" {
		t.Errorf("kind = %q, want %q (indistinguishable from a plain bash tab)", body["kind"], "bash")
	}
	// A REAL in-memory session the WS layer can attach to (mgr.Get must find it).
	sid, _ := body["id"].(string)
	if sid == "" {
		t.Fatalf("reattach returned empty id; body=%v", body)
	}
	if _, ok := mgr.Get(sid); !ok {
		t.Errorf("reattach session %q not in manager — WS could not attach", sid)
	}

	// No duplicate row: still exactly one row for this name.
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tmux_sessions WHERE name = ?`, name).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != 1 {
		t.Errorf("tmux_sessions rows for %q = %d, want 1 (no mint on reattach)", name, count)
	}

	// Reattaching to a name that has no row → 404 honest copy.
	status, body = doJSON(t, "POST", srv.URL+"/api/sessions",
		map[string]any{"task_id": id, "reattach_tmux_name": fmt.Sprintf("kangent-%d-99", id)})
	if status != http.StatusNotFound {
		t.Fatalf("reattach unknown name: status = %d, want 404; body=%v", status, body)
	}
	if body["error"] != "no session to reattach" {
		t.Errorf("error = %q, want %q", body["error"], "no session to reattach")
	}

	// Clean up the in-memory session before the harness tears down.
	if s, ok := mgr.Get(sid); ok {
		s.Stop()
	}
	awaitHasSession(t, c, name, false)
}

// TestSessionTmuxReattachPreservesCustomLabel is the GAP-01 regression (TABS-01):
// a tmux tab renamed to a CUSTOM label must keep that label when it reattaches
// after a restart. The reattach path reads the persisted tmux_sessions.label but
// used to drop it — Manager.Spawn re-derived "Bash N" (no label param) and the
// post-spawn back-fill then overwrote the stored custom label with that default.
// Both the returned session label AND the persisted row must stay the custom name.
// Skip-guarded on tmux availability per the package convention.
func TestSessionTmuxReattachPreservesCustomLabel(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	c := tmux.Client{Socket: fmt.Sprintf("ktest-reattach-lbl-%d", os.Getpid()), ConfPath: "/dev/null"}
	t.Cleanup(func() { _ = c.KillServer(context.Background()) })
	srv, mgr, db := newTmuxSessionServer(t, c)
	id, wtPath := worktreeTask(t, srv, "Renamed Survivor")

	// Post-restart survivor with a CUSTOM label (not the "Bash N" default), a live
	// tmux session under the same name, and no in-memory session.
	const custom = "deploy box"
	name := fmt.Sprintf("kamacu-%d-1", id)
	if _, err := db.Exec(`INSERT INTO tmux_sessions (task_id, n, name, label) VALUES (?, 1, ?, ?)`, id, name, custom); err != nil {
		t.Fatalf("seed tmux_sessions row: %v", err)
	}
	detach := append(c.BaseArgs(), "new-session", "-d", "-s", name, "-c", wtPath)
	if err := exec.Command("tmux", detach...).Run(); err != nil {
		t.Fatalf("seed surviving tmux session: %v", err)
	}
	awaitHasSession(t, c, name, true)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions",
		map[string]any{"task_id": id, "reattach_tmux_name": name})
	if status != http.StatusCreated {
		t.Fatalf("reattach: status = %d, want 201; body=%v", status, body)
	}

	// The reattached session must surface the CUSTOM label, not a re-derived "Bash N".
	if body["label"] != custom {
		t.Errorf("reattach label = %q, want %q (custom label dropped on reattach)", body["label"], custom)
	}

	// The persisted row must still hold the custom label — the back-fill must not
	// clobber it back to the derived default.
	var gotLabel string
	if err := db.QueryRow(`SELECT label FROM tmux_sessions WHERE name = ?`, name).Scan(&gotLabel); err != nil {
		t.Fatalf("read tmux_sessions label: %v", err)
	}
	if gotLabel != custom {
		t.Errorf("persisted label = %q, want %q (back-fill clobbered the stored custom label)", gotLabel, custom)
	}

	// Clean up the in-memory session before the harness tears down.
	if sid, _ := body["id"].(string); sid != "" {
		if s, ok := mgr.Get(sid); ok {
			s.Stop()
		}
	}
	awaitHasSession(t, c, name, false)
}

// TestTaskDeleteKillsDetachedTmux is TMUX-08 / D-93 at the HTTP layer: deleting
// a task kills its live DETACHED tmux session (a survivor with no in-memory
// session — StopAllForTask cannot see it) and removes its tmux_sessions rows
// BEFORE the task row delete, so no orphan shell stays cwd'd in the doomed
// worktree. Skip-guarded on tmux availability per the package convention.
func TestTaskDeleteKillsDetachedTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	c := tmux.Client{Socket: fmt.Sprintf("ktest-taskdel-%d", os.Getpid()), ConfPath: "/dev/null"}
	t.Cleanup(func() { _ = c.KillServer(context.Background()) })
	srv, _, db := newTmuxSessionServer(t, c)
	id, wtPath := worktreeTask(t, srv, "Doomed With Shell")

	// Persisted row + a still-running DETACHED tmux session under that name,
	// but NO in-memory session — exactly a leave/restart survivor the task
	// delete must reach directly.
	name := fmt.Sprintf("kangent-%d-1", id)
	if _, err := db.Exec(
		`INSERT INTO tmux_sessions (task_id, n, name, label) VALUES (?, 1, ?, 'Bash 1')`, id, name); err != nil {
		t.Fatalf("seed tmux_sessions row: %v", err)
	}
	detach := append(c.BaseArgs(), "new-session", "-d", "-s", name, "-c", wtPath)
	if err := exec.Command("tmux", detach...).Run(); err != nil {
		t.Fatalf("seed surviving tmux session: %v", err)
	}
	awaitHasSession(t, c, name, true)

	status, body := doJSON(t, "DELETE", fmt.Sprintf("%s/api/tasks/%d", srv.URL, id), nil)
	if status != http.StatusNoContent {
		t.Fatalf("task delete: status = %d, want 204; body=%v", status, body)
	}
	// The detached tmux session is gone (D-93: kill before row delete).
	awaitHasSession(t, c, name, false)
	// Its tmux_sessions rows are removed explicitly (no FK cascade, migration 00005).
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tmux_sessions WHERE task_id = ?`, id).Scan(&rows); err != nil {
		t.Fatalf("count tmux_sessions rows: %v", err)
	}
	if rows != 0 {
		t.Errorf("tmux_sessions rows for deleted task = %d, want 0", rows)
	}
}

// TestSessionTmuxReattachRejectsAgent is the bash-only guard: a reattach
// request carrying kind=agent is a 400 — reattach reconnects a bash tmux tab,
// never an agent. tmux-independent (the guard fires before any tmux work).
func TestSessionTmuxReattachRejectsAgent(t *testing.T) {
	srv, _, _ := newTmuxSessionServer(t, tmux.Client{Socket: "ktest-unused", ConfPath: "/dev/null"})
	id, _ := worktreeTask(t, srv, "Agent Reattach")

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions",
		map[string]any{"task_id": id, "kind": "agent", "reattach_tmux_name": "kangent-1-1"})
	if status != http.StatusBadRequest {
		t.Fatalf("agent reattach: status = %d, want 400; body=%v", status, body)
	}
	if body["error"] != "reattach requires a bash session" {
		t.Errorf("error = %q, want %q", body["error"], "reattach requires a bash session")
	}
}

// TestSessionTmuxSpawnMissingBinaryHTTP is D-84 end-to-end: the shell setting
// stored as tmux (raw SQL — simulating "stored earlier, binary removed
// later"; Set would re-validate and reject) and tmux gone from PATH yields an
// honest 409 with the exact copy, never a silent bash fallback — and the
// reserved tmux_sessions row is released.
func TestSessionTmuxSpawnMissingBinaryHTTP(t *testing.T) {
	srv, _, db := newTmuxSessionServer(t, tmux.Client{Socket: "ktest-unused", ConfPath: "/dev/null"})
	id, _ := worktreeTask(t, srv, "Tmux Removed") // before the PATH scrub: git needs PATH

	if _, err := db.Exec(`INSERT INTO settings(key, value) VALUES('shell', 'tmux')`); err != nil {
		t.Fatalf("raw settings insert: %v", err)
	}
	t.Setenv("PATH", t.TempDir()) // empty dir: LookPath("tmux") must fail

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id})
	if status != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%v", status, body)
	}
	if body["error"] != "tmux not found — change the shell setting or reinstall" {
		t.Errorf("error = %q, want %q", body["error"], "tmux not found — change the shell setting or reinstall")
	}

	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tmux_sessions`).Scan(&count); err != nil {
		t.Fatalf("count tmux_sessions: %v", err)
	}
	if count != 0 {
		t.Errorf("tmux_sessions rows = %d after failed spawn, want 0 (reserved name released)", count)
	}
}

// TestSessionTmuxDevRouteRejected: the unscoped /terminal dev spawn (no
// task_id) with shell=tmux stored gets an honest 409 — NEVER a bare tmux exec
// on the user's default socket. Raw insert keeps this test tmux-independent.
func TestSessionTmuxDevRouteRejected(t *testing.T) {
	srv, _, db := newTmuxSessionServer(t, tmux.Client{Socket: "ktest-unused", ConfPath: "/dev/null"})

	if _, err := db.Exec(`INSERT INTO settings(key, value) VALUES('shell', 'tmux')`); err != nil {
		t.Fatalf("raw settings insert: %v", err)
	}

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%v", status, body)
	}
	if body["error"] != "tmux shells need a task — open a task's terminal" {
		t.Errorf("error = %q, want %q", body["error"], "tmux shells need a task — open a task's terminal")
	}
}

// claudeSessionIDFor reads tasks.claude_session_id for a task.
func claudeSessionIDFor(t *testing.T, db *sql.DB, taskID int64) sql.NullString {
	t.Helper()
	var csid sql.NullString
	if err := db.QueryRow(`SELECT claude_session_id FROM tasks WHERE id = ?`, taskID).Scan(&csid); err != nil {
		t.Fatalf("read claude_session_id: %v", err)
	}
	return csid
}

func TestSessionAgentSpawn(t *testing.T) {
	srv, _, db := newAgentServer(t)
	id, _ := worktreeTask(t, srv, "Agent Work")

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent"})
	if status != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%v", status, body)
	}
	if body["label"] != "Agent" {
		t.Errorf("label = %q, want %q", body["label"], "Agent")
	}
	if body["kind"] != "agent" {
		t.Errorf("kind = %q, want %q", body["kind"], "agent")
	}
	if body["agentStatus"] != "idle" && body["agentStatus"] != "working" {
		t.Errorf("agentStatus = %q, want %q (awaiting first observation)", body["agentStatus"], "idle or working")
	}

	// The claude session id is persisted on the task row BEFORE the reply —
	// the Phase 5 --resume key.
	csid := claudeSessionIDFor(t, db, id)
	if !csid.Valid {
		t.Fatal("tasks.claude_session_id is NULL after agent spawn")
	}
	if _, err := uuid.Parse(csid.String); err != nil {
		t.Errorf("claude_session_id %q does not parse as a uuid: %v", csid.String, err)
	}
}

func TestSessionAgentOnePerTask(t *testing.T) {
	srv, _, _ := newAgentServer(t)
	id, _ := worktreeTask(t, srv, "One Agent")

	if status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent"}); status != http.StatusCreated {
		t.Fatalf("first spawn: status = %d; body=%v", status, body)
	}
	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent"})
	if status != http.StatusConflict {
		t.Fatalf("second spawn: status = %d, want 409; body=%v", status, body)
	}
	if body["error"] != "agent session already running" {
		t.Errorf("error = %q, want %q", body["error"], "agent session already running")
	}
}

func TestSessionAgentRestartAfterExit(t *testing.T) {
	srv, mgr, db := newAgentServer(t)
	id, _ := worktreeTask(t, srv, "Start Again")

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent"})
	if status != http.StatusCreated {
		t.Fatalf("first spawn: status = %d; body=%v", status, body)
	}
	first := claudeSessionIDFor(t, db, id)
	if !first.Valid {
		t.Fatal("claude_session_id NULL after first spawn")
	}
	stopAndWait(t, mgr, body["id"].(string))

	// "Reset session" (D-41, revised at checkpoint): a FRESH session after the first exited — 201, and
	// the persisted claude_session_id is overwritten (latest wins).
	status, body = doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent"})
	if status != http.StatusCreated {
		t.Fatalf("respawn after exit: status = %d, want 201; body=%v", status, body)
	}
	second := claudeSessionIDFor(t, db, id)
	if !second.Valid {
		t.Fatal("claude_session_id NULL after respawn")
	}
	if _, err := uuid.Parse(second.String); err != nil {
		t.Errorf("respawned claude_session_id %q does not parse as a uuid: %v", second.String, err)
	}
	if second.String == first.String {
		t.Errorf("claude_session_id not overwritten on respawn: still %q", first.String)
	}
}

func TestSessionAgentValidation(t *testing.T) {
	srv, _, _ := newAgentServer(t)

	// kind=agent without task_id: agents always need a worktree — same gate
	// as a worktree-less task (D-30 wording contract).
	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"kind": "agent"})
	if status != http.StatusConflict {
		t.Fatalf("agent without task_id: status = %d, want 409; body=%v", status, body)
	}
	if body["error"] != "task has no worktree" {
		t.Errorf("error = %q, want %q", body["error"], "task has no worktree")
	}

	// kind=agent on a task with NULL worktree_path.
	pid := createBrokenProject(t, srv)
	id := taskID(t, createTask(t, srv, pid, "Treeless Agent"))
	status, body = doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent"})
	if status != http.StatusConflict {
		t.Fatalf("agent on worktree-less task: status = %d, want 409; body=%v", status, body)
	}
	if body["error"] != "task has no worktree" {
		t.Errorf("error = %q, want %q", body["error"], "task has no worktree")
	}

	// Unknown kind value -> 400.
	status, body = doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"kind": "bogus"})
	if status != http.StatusBadRequest {
		t.Fatalf("invalid kind: status = %d, want 400; body=%v", status, body)
	}
	if body["error"] != "invalid kind" {
		t.Errorf("error = %q, want %q", body["error"], "invalid kind")
	}

	// Explicit kind=bash stays the Phase 3 task-scoped bash path.
	tid, _ := worktreeTask(t, srv, "Explicit Bash")
	status, body = doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": tid, "kind": "bash"})
	if status != http.StatusCreated {
		t.Fatalf("explicit bash: status = %d, want 201; body=%v", status, body)
	}
	if body["label"] != "Bash 1" {
		t.Errorf("explicit bash label = %q, want %q", body["label"], "Bash 1")
	}
}

func TestSessionListEmpty(t *testing.T) {
	srv, _ := newSessionServer(t)

	resp, err := http.Get(srv.URL + "/api/sessions")
	if err != nil {
		t.Fatalf("GET /api/sessions: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, raw)
	}
	// Empty list must be JSON [] — never null.
	if got := strings.TrimSpace(string(raw)); got != "[]" {
		t.Errorf("empty list body = %q, want %q", got, "[]")
	}
}

func TestSessionCreateAndList(t *testing.T) {
	srv, _ := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d, want 201; body=%v", status, body)
	}
	if id, ok := body["id"].(string); !ok || id == "" {
		t.Errorf("id = %v, want non-empty string", body["id"])
	}
	if body["label"] != "bash #1" {
		t.Errorf("label = %q, want %q", body["label"], "bash #1")
	}
	if body["status"] != "running" {
		t.Errorf("status = %q, want %q", body["status"], "running")
	}
	if created, ok := body["createdAt"].(string); !ok || created == "" {
		t.Errorf("createdAt = %v, want non-empty string", body["createdAt"])
	}

	listStatus, list := doJSONList(t, srv.URL+"/api/sessions")
	if listStatus != http.StatusOK {
		t.Fatalf("list: status = %d, want 200", listStatus)
	}
	if len(list) != 1 {
		t.Fatalf("list len = %d, want 1", len(list))
	}
	if list[0]["id"] != body["id"] {
		t.Errorf("listed id = %v, want %v", list[0]["id"], body["id"])
	}
}

func TestSessionStop(t *testing.T) {
	srv, mgr := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	id := body["id"].(string)

	status, _ = doJSON(t, "POST", srv.URL+"/api/sessions/"+id+"/stop", nil)
	if status != http.StatusAccepted {
		t.Fatalf("stop: status = %d, want 202", status)
	}

	// Stop is async (202) — wait for the session to actually exit.
	sess, ok := mgr.Get(id)
	if !ok {
		t.Fatal("session vanished from manager")
	}
	select {
	case <-sess.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("session did not exit after stop")
	}

	// Idempotent: stopping an already-exited session is still 202.
	status, _ = doJSON(t, "POST", srv.URL+"/api/sessions/"+id+"/stop", nil)
	if status != http.StatusAccepted {
		t.Fatalf("repeated stop: status = %d, want 202", status)
	}

	// Unknown id → 404 with the {"error"} contract.
	status, body = doJSON(t, "POST", srv.URL+"/api/sessions/nonexistent/stop", nil)
	if status != http.StatusNotFound {
		t.Fatalf("unknown stop: status = %d, want 404", status)
	}
	if body["error"] != "session not found" {
		t.Errorf("error = %q, want %q", body["error"], "session not found")
	}
}

func TestSessionStopSource(t *testing.T) {
	for _, source := range []string{"", "external", "terminal", "invalid"} {
		t.Run(source, func(t *testing.T) {
			srv, mgr := newSessionServer(t)
			status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
			if status != http.StatusCreated {
				t.Fatalf("create: %d %v", status, body)
			}
			id := body["id"].(string)
			var request any
			if source != "" {
				request = map[string]string{"source": source}
			}
			status, _ = doJSON(t, "POST", srv.URL+"/api/sessions/"+id+"/stop", request)
			sess, _ := mgr.Get(id)
			if source == "invalid" {
				if status != http.StatusBadRequest || sess.Info().Status != session.StatusRunning {
					t.Fatalf("invalid source: status=%d session=%+v", status, sess.Info())
				}
				return
			}
			if status != http.StatusAccepted {
				t.Fatalf("stop: %d", status)
			}
			select {
			case <-sess.Done():
			case <-time.After(15 * time.Second):
				t.Fatal("session did not exit")
			}
			want := source
			if want == "" {
				want = "external"
			}
			if got := sess.Info().ExitSource; got != want {
				t.Fatalf("exit source = %q, want %q", got, want)
			}
		})
	}
}

func TestSessionDelete(t *testing.T) {
	srv, mgr := newSessionServer(t)

	// Running session → 409.
	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	runningID := body["id"].(string)
	status, body = doJSON(t, "DELETE", srv.URL+"/api/sessions/"+runningID, nil)
	if status != http.StatusConflict {
		t.Fatalf("delete running: status = %d, want 409; body=%v", status, body)
	}
	if body["error"] != "session is still running. Stop it first." {
		t.Errorf("error = %q, want %q", body["error"], "session is still running. Stop it first.")
	}

	// Exited session → 204, and it disappears from the list.
	sess, ok := mgr.Get(runningID)
	if !ok {
		t.Fatal("session vanished from manager")
	}
	exitSession(t, sess)
	status, _ = doJSON(t, "DELETE", srv.URL+"/api/sessions/"+runningID, nil)
	if status != http.StatusNoContent {
		t.Fatalf("delete exited: status = %d, want 204", status)
	}
	listStatus, list := doJSONList(t, srv.URL+"/api/sessions")
	if listStatus != http.StatusOK {
		t.Fatalf("list: status = %d, want 200", listStatus)
	}
	for _, item := range list {
		if item["id"] == runningID {
			t.Errorf("deleted session %s still listed", runningID)
		}
	}

	// Unknown id → 404.
	status, body = doJSON(t, "DELETE", srv.URL+"/api/sessions/nonexistent", nil)
	if status != http.StatusNotFound {
		t.Fatalf("delete unknown: status = %d, want 404; body=%v", status, body)
	}
	if body["error"] != "session not found" {
		t.Errorf("error = %q, want %q", body["error"], "session not found")
	}
}

// ---------------------------------------------------------------------------
// Tab rename (Phase 24, plan 01): PATCH /api/sessions/{id} renames the
// in-memory label and persists tmux tabs to tmux_sessions.label (TABS-01/02),
// an empty commit re-derives Bash N (D-05), and reconcile never surfaces the
// old "Bash ?" sentinel for an empty label (D-04).
// ---------------------------------------------------------------------------

// spawnTmuxTab stores shell=tmux and spawns one tmux tab for the task, returning
// its in-memory session id and tmux name. Waits for the tmux session to be live.
func spawnTmuxTab(t *testing.T, srv *httptest.Server, db *sql.DB, c tmux.Client, taskID int64) (string, string) {
	t.Helper()
	if err := settings.Set(db, settings.KeyShell, "tmux"); err != nil {
		t.Fatalf("set shell=tmux: %v", err)
	}
	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": taskID})
	if status != http.StatusCreated {
		t.Fatalf("spawn tmux tab: status = %d, want 201; body=%v", status, body)
	}
	sid, _ := body["id"].(string)
	if sid == "" {
		t.Fatalf("spawn tmux tab returned empty id; body=%v", body)
	}
	name := fmt.Sprintf("kamacu-%d-1", taskID)
	awaitHasSession(t, c, name, true)
	return sid, name
}

// TestRenameTmuxSession is TABS-01/02 at the HTTP layer: renaming a live tmux
// tab returns 200 with the new label AND persists it to tmux_sessions.label so
// it survives a restart. Skip-guarded on tmux availability.
func TestRenameTmuxSession(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	c := tmux.Client{Socket: fmt.Sprintf("ktest-rename-%d", os.Getpid()), ConfPath: "/dev/null"}
	t.Cleanup(func() { _ = c.KillServer(context.Background()) })
	srv, mgr, db := newTmuxSessionServer(t, c)
	id, _ := worktreeTask(t, srv, "Renamable Tab")
	sid, name := spawnTmuxTab(t, srv, db, c, id)

	status, body := doJSON(t, "PATCH", srv.URL+"/api/sessions/"+sid, map[string]any{"label": "my-server"})
	if status != http.StatusOK {
		t.Fatalf("rename: status = %d, want 200; body=%v", status, body)
	}
	if body["label"] != "my-server" {
		t.Errorf("response label = %q, want %q", body["label"], "my-server")
	}
	// Persisted to the row so it survives a restart.
	var gotLabel string
	if err := db.QueryRow(`SELECT label FROM tmux_sessions WHERE name = ?`, name).Scan(&gotLabel); err != nil {
		t.Fatalf("read tmux_sessions label: %v", err)
	}
	if gotLabel != "my-server" {
		t.Errorf("persisted label = %q, want %q", gotLabel, "my-server")
	}

	// Clean up the in-memory session before teardown.
	if s, ok := mgr.Get(sid); ok {
		s.Stop()
	}
	awaitHasSession(t, c, name, false)
}

// TestRenameUnknownSession is T-24-02: a PATCH against an id with no live
// session is 404 — a client can never rename an arbitrary/foreign session. The
// guard fires before any tmux work, so this is tmux-independent.
func TestRenameUnknownSession(t *testing.T) {
	srv, _, _ := newTmuxSessionServer(t, tmux.Client{Socket: "ktest-unused", ConfPath: "/dev/null"})

	status, body := doJSON(t, "PATCH", srv.URL+"/api/sessions/does-not-exist",
		map[string]any{"label": "whatever"})
	if status != http.StatusNotFound {
		t.Fatalf("rename unknown: status = %d, want 404; body=%v", status, body)
	}
	if body["error"] != "session not found" {
		t.Errorf("error = %q, want %q", body["error"], "session not found")
	}
}

// TestRenameEmptyResetsDefault is D-05: renaming a tmux tab to a custom name,
// then committing a whitespace-only label, resets it to the re-derived Bash <n>
// default — never the old "Bash ?" sentinel. Skip-guarded on tmux availability.
func TestRenameEmptyResetsDefault(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	c := tmux.Client{Socket: fmt.Sprintf("ktest-reset-%d", os.Getpid()), ConfPath: "/dev/null"}
	t.Cleanup(func() { _ = c.KillServer(context.Background()) })
	srv, mgr, db := newTmuxSessionServer(t, c)
	id, _ := worktreeTask(t, srv, "Reset Tab")
	sid, name := spawnTmuxTab(t, srv, db, c, id)

	// First give it a custom name.
	if status, body := doJSON(t, "PATCH", srv.URL+"/api/sessions/"+sid,
		map[string]any{"label": "custom"}); status != http.StatusOK || body["label"] != "custom" {
		t.Fatalf("custom rename: status = %d, label=%v; want 200/custom", status, body["label"])
	}

	// Whitespace-only commit resets to the derived Bash 1 (the row's ordinal).
	status, body := doJSON(t, "PATCH", srv.URL+"/api/sessions/"+sid, map[string]any{"label": "   "})
	if status != http.StatusOK {
		t.Fatalf("empty reset: status = %d, want 200; body=%v", status, body)
	}
	if body["label"] != "Bash 1" {
		t.Errorf("reset label = %q, want %q", body["label"], "Bash 1")
	}
	if body["label"] == "Bash ?" {
		t.Errorf("reset label surfaced the forbidden sentinel: %q", body["label"])
	}
	// The reset is persisted too.
	var gotLabel string
	if err := db.QueryRow(`SELECT label FROM tmux_sessions WHERE name = ?`, name).Scan(&gotLabel); err != nil {
		t.Fatalf("read tmux_sessions label: %v", err)
	}
	if gotLabel != "Bash 1" {
		t.Errorf("persisted reset label = %q, want %q", gotLabel, "Bash 1")
	}

	if s, ok := mgr.Get(sid); ok {
		s.Stop()
	}
	awaitHasSession(t, c, name, false)
}

// TestReconcileNeverShowsBashQuestion is D-04 at the reconcile path: a persisted
// row with an EMPTY label (a pre-write / failed-back-fill survivor) whose name
// is kamacu-<task>-3 reconciles to "Bash 3", NEVER the old "Bash ?" sentinel,
// when the tmux session is alive. Skip-guarded on tmux availability.
func TestReconcileNeverShowsBashQuestion(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	c := tmux.Client{Socket: fmt.Sprintf("ktest-reconcile-%d", os.Getpid()), ConfPath: "/dev/null"}
	t.Cleanup(func() { _ = c.KillServer(context.Background()) })
	srv, _, db := newTmuxSessionServer(t, c)
	id, wtPath := worktreeTask(t, srv, "Empty Label Survivor")

	// Simulate a survivor whose label was never written (column left ''), with a
	// name carrying ordinal 3, plus a live detached tmux session under it and NO
	// in-memory session — exactly what reconcile surfaces as orphaned.
	name := fmt.Sprintf("kamacu-%d-3", id)
	if _, err := db.Exec(`INSERT INTO tmux_sessions (task_id, n, name, label) VALUES (?, 3, ?, '')`, id, name); err != nil {
		t.Fatalf("seed empty-label row: %v", err)
	}
	detach := append(c.BaseArgs(), "new-session", "-d", "-s", name, "-c", wtPath)
	if err := exec.Command("tmux", detach...).Run(); err != nil {
		t.Fatalf("seed surviving tmux session: %v", err)
	}
	awaitHasSession(t, c, name, true)
	t.Cleanup(func() { _ = c.KillSession(context.Background(), name) })

	status, list := doJSONList(t, fmt.Sprintf("%s/api/sessions?task_id=%d", srv.URL, id))
	if status != http.StatusOK {
		t.Fatalf("list: status = %d, want 200", status)
	}
	var found *map[string]any
	for i := range list {
		if list[i]["tmuxName"] == name {
			found = &list[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("reconciled survivor %q not in list: %v", name, list)
	}
	if (*found)["label"] != "Bash 3" {
		t.Errorf("reconciled label = %q, want %q (re-derived from name ordinal)", (*found)["label"], "Bash 3")
	}
	if (*found)["label"] == "Bash ?" {
		t.Errorf("reconciled label surfaced the forbidden sentinel: %q", (*found)["label"])
	}
}

// ---------------------------------------------------------------------------
// Phase 08 read-only endpoints (MCPSESS-01/02/03 server-side): get_session,
// get_session_output, list ?project_id filter, and the D-10 JOIN wire shape.
// ---------------------------------------------------------------------------

// getJSON issues a GET and returns the raw body bytes + status (needed for the
// output envelope whose base64 payload is awkward to assert via doJSON).
func getJSON(t *testing.T, url string) (int, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, raw
}

// waitForOutput polls the session's snapshot until want appears (≤5s).
func waitForOutput(t *testing.T, sess *session.Session, want []byte) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if bytes.Contains(sess.Snapshot(), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("marker %q never appeared in snapshot:\n%s", want, sess.Snapshot())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestGetSession_Happy is MCPSESS-02 server-side: GET /api/sessions/{id} for a
// live task-scoped bash session returns 200 with id, status, and the D-10 JOIN
// fields taskTitle/projectName/agentName.
func TestGetSession_Happy(t *testing.T) {
	srv, mgr := newTaskSessionServer(t)
	id, _ := worktreeTask(t, srv, "Read My Status")

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id})
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid, _ := body["id"].(string)
	if sid == "" {
		t.Fatalf("no id in create response: %v", body)
	}
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatalf("session %q not in manager", sid)
	}
	t.Cleanup(func() { sess.Stop() })

	// GET /api/sessions/{id} returns the live snapshot + JOIN fields.
	gstatus, gbody := doJSON(t, "GET", srv.URL+"/api/sessions/"+sid, nil)
	if gstatus != http.StatusOK {
		t.Fatalf("get_session: status = %d, want 200; body=%v", gstatus, gbody)
	}
	if gbody["id"] != sid {
		t.Errorf("get_session id = %v, want %q", gbody["id"], sid)
	}
	if gbody["status"] != "running" {
		t.Errorf("get_session status = %v, want %q", gbody["status"], "running")
	}
	if gbody["taskId"] != float64(id) {
		t.Errorf("get_session taskId = %v, want %d", gbody["taskId"], id)
	}
	// D-10 JOIN fields: title matches the task; projectName matches the project
	// repo dir basename; agentName is the default Claude Code seed (migration 00013).
	if gbody["taskTitle"] != "Read My Status" {
		t.Errorf("get_session taskTitle = %v, want %q", gbody["taskTitle"], "Read My Status")
	}
	if gbody["projectName"] == "" {
		t.Errorf("get_session projectName empty for task-scoped session: %v", gbody)
	}
	if gbody["agentName"] == "" {
		t.Errorf("get_session agentName empty for task-scoped session: %v", gbody)
	}
}

// TestGetSession_UnknownID_404 is D-12 / D-13: an unknown/gone id returns 404
// with the {"error"} contract — never a 200 with empty fields, never a 500.
func TestGetSession_UnknownID_404(t *testing.T) {
	srv, _ := newSessionServer(t)

	status, body := doJSON(t, "GET", srv.URL+"/api/sessions/"+uuid.NewString(), nil)
	if status != http.StatusNotFound {
		t.Fatalf("unknown id: status = %d, want 404; body=%v", status, body)
	}
	if body["error"] != "session not found" {
		t.Errorf("error = %q, want %q", body["error"], "session not found")
	}
}

// TestGetSession_ExitedStillWorks is D-12: an EXITED in-memory session still
// returns 200 with its final Info (Snapshot/Info survive exit). The handler
// does not race the exit path.
func TestGetSession_ExitedStillWorks(t *testing.T) {
	srv, mgr := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatal("session not in manager")
	}
	exitSession(t, sess)

	gstatus, gbody := doJSON(t, "GET", srv.URL+"/api/sessions/"+sid, nil)
	if gstatus != http.StatusOK {
		t.Fatalf("get_session exited: status = %d, want 200; body=%v", gstatus, gbody)
	}
	if gbody["status"] != "exited" {
		t.Errorf("get_session exited status = %v, want %q", gbody["status"], "exited")
	}
	if gbody["id"] != sid {
		t.Errorf("get_session exited id = %v, want %q", gbody["id"], sid)
	}
}

// TestGetSessionOutput_Happy is MCPSESS-03 server-side: the default bytes
// (4096) returns a base64 envelope with bytes <= requested and a tail that
// matches the live snapshot.
func TestGetSessionOutput_Happy(t *testing.T) {
	srv, mgr := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatal("session not in manager")
	}
	t.Cleanup(func() { sess.Stop() })

	// Drive real output: echo a marker, wait for it to land in the ring.
	const marker = "kamacu-output-marker-12345"
	if err := sess.WriteInput([]byte("echo " + marker + "\n")); err != nil {
		t.Fatalf("write input: %v", err)
	}
	waitForOutput(t, sess, []byte(marker))

	// Default bytes (no query) and an explicit small bytes both work.
	for _, q := range []string{"", "?bytes=1024"} {
		gstatus, raw := getJSON(t, srv.URL+"/api/sessions/"+sid+"/output"+q)
		if gstatus != http.StatusOK {
			t.Fatalf("get_session_output%s: status = %d, want 200; body=%s", q, gstatus, raw)
		}
		var env struct {
			Encoding string `json:"encoding"`
			Output   string `json:"output"`
			Bytes    int    `json:"bytes"`
			Clamped  bool   `json:"clamped"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("decode envelope: %v\n%s", err, raw)
		}
		if env.Encoding != "base64" {
			t.Errorf("encoding = %q, want %q", env.Encoding, "base64")
		}
		wantMax := 1024
		if q == "" {
			wantMax = 4096
		}
		if env.Bytes <= 0 {
			t.Errorf("bytes = %d, want > 0", env.Bytes)
		}
		if env.Bytes > wantMax {
			t.Errorf("bytes = %d, want <= %d", env.Bytes, wantMax)
		}
		if env.Clamped {
			t.Errorf("clamped = true, want false for a request under the cap")
		}
		// Decoded payload is the ring tail → must contain the marker.
		decoded, err := base64.StdEncoding.DecodeString(env.Output)
		if err != nil {
			t.Fatalf("decode base64 output: %v", err)
		}
		if !bytes.Contains(decoded, []byte(marker)) {
			t.Errorf("decoded output missing marker %q:\n%s", marker, decoded)
		}
	}
}

// TestGetSessionOutput_Clamp is D-06 / T-08-02: bytes=999999 clamps to
// maxOutputBytes (512*1024) and sets clamped=true; the returned bytes never
// exceed the cap.
func TestGetSessionOutput_Clamp(t *testing.T) {
	srv, _ := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)

	gstatus, raw := getJSON(t, srv.URL+"/api/sessions/"+sid+"/output?bytes=999999")
	if gstatus != http.StatusOK {
		t.Fatalf("get_session_output clamp: status = %d, want 200; body=%s", gstatus, raw)
	}
	var env struct {
		Bytes   int  `json:"bytes"`
		Clamped bool `json:"clamped"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode envelope: %v\n%s", err, raw)
	}
	if !env.Clamped {
		t.Errorf("clamped = false, want true (bytes=999999 must clamp)")
	}
	if env.Bytes > 524288 {
		t.Errorf("bytes = %d, want <= 524288 (maxOutputBytes)", env.Bytes)
	}
}

// TestGetSessionOutput_UnknownID_404 mirrors the get_session 404 contract.
func TestGetSessionOutput_UnknownID_404(t *testing.T) {
	srv, _ := newSessionServer(t)

	status, body := doJSON(t, "GET", srv.URL+"/api/sessions/"+uuid.NewString()+"/output", nil)
	if status != http.StatusNotFound {
		t.Fatalf("unknown id: status = %d, want 404; body=%v", status, body)
	}
	if body["error"] != "session not found" {
		t.Errorf("error = %q, want %q", body["error"], "session not found")
	}
}

// TestGetSessionOutput_BadBytes_400: a non-numeric bytes value is an honest 400.
func TestGetSessionOutput_BadBytes_400(t *testing.T) {
	srv, _ := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)

	status, body = doJSON(t, "GET", srv.URL+"/api/sessions/"+sid+"/output?bytes=abc", nil)
	if status != http.StatusBadRequest {
		t.Fatalf("bad bytes: status = %d, want 400; body=%v", status, body)
	}
	if body["error"] != "invalid bytes" {
		t.Errorf("error = %q, want %q", body["error"], "invalid bytes")
	}
}

// TestListSessions_ProjectID is MCPSESS-01 server-side: ?project_id=N returns
// only sessions whose task belongs to that project. A project with no tasks
// returns JSON [] (never null); a project with one task and a task-scoped
// session returns exactly that one entry; a dev session is never included
// (TaskID==0 can't match any project's task set).
func TestListSessions_ProjectID(t *testing.T) {
	srv, _ := newTaskSessionServer(t)
	// Create the project + a provisioned task on it so we can filter by project
	// id (worktreeTask only returns taskID + worktreePath — we need the project).
	pid := createProject(t, srv, gitRepoWithCommit(t))
	tid := taskID(t, createTask(t, srv, pid, "P1 Task"))

	// Empty project (no tasks, no sessions) → JSON [].
	pid2 := createProject(t, srv, gitRepo(t))
	status, raw := getJSON(t, fmt.Sprintf("%s/api/sessions?project_id=%d", srv.URL, pid2))
	if status != http.StatusOK {
		t.Fatalf("empty project: status = %d, want 200; body=%s", status, raw)
	}
	if got := strings.TrimSpace(string(raw)); got != "[]" {
		t.Errorf("empty project list body = %q, want %q", got, "[]")
	}

	// Invalid project_id → 400 (same posture as the existing task_id filter).
	status, body := doJSON(t, "GET", srv.URL+"/api/sessions?project_id=abc", nil)
	if status != http.StatusBadRequest {
		t.Fatalf("bad project_id: status = %d, want 400; body=%v", status, body)
	}
	if body["error"] != "invalid project_id" {
		t.Errorf("error = %q, want %q", body["error"], "invalid project_id")
	}

	// A task-scoped session is included; a dev session is not.
	taskStatus, taskBody := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": tid})
	if taskStatus != http.StatusCreated {
		t.Fatalf("task spawn: status = %d; body=%v", taskStatus, taskBody)
	}
	taskSid, _ := taskBody["id"].(string)
	devStatus, _ := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if devStatus != http.StatusCreated {
		t.Fatalf("dev spawn: status = %d", devStatus)
	}

	status, list := doJSONList(t, fmt.Sprintf("%s/api/sessions?project_id=%d", srv.URL, pid))
	if status != http.StatusOK {
		t.Fatalf("project list: status = %d, want 200", status)
	}
	if len(list) != 1 {
		t.Fatalf("project list len = %d, want 1 (only the task session): %v", len(list), list)
	}
	if list[0]["id"] != taskSid {
		t.Errorf("project list entry id = %v, want %q", list[0]["id"], taskSid)
	}
}

// TestListSessions_JoinFields is D-10 regression: the unfiltered list response
// entries include taskTitle/projectName/agentName for task-scoped sessions and
// omit them (omitempty) for dev sessions.
func TestListSessions_JoinFields(t *testing.T) {
	srv, _ := newTaskSessionServer(t)
	tid, _ := worktreeTask(t, srv, "Join Me")

	// One task session + one dev session.
	taskStatus, taskBody := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": tid})
	if taskStatus != http.StatusCreated {
		t.Fatalf("task spawn: status = %d; body=%v", taskStatus, taskBody)
	}
	devStatus, devBody := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if devStatus != http.StatusCreated {
		t.Fatalf("dev spawn: status = %d; body=%v", devStatus, devBody)
	}

	status, list := doJSONList(t, srv.URL+"/api/sessions")
	if status != http.StatusOK {
		t.Fatalf("list: status = %d, want 200", status)
	}
	var taskEntry, devEntry map[string]any
	for _, e := range list {
		switch e["id"] {
		case taskBody["id"]:
			taskEntry = e
		case devBody["id"]:
			devEntry = e
		}
	}
	if taskEntry == nil {
		t.Fatalf("task session %q missing from list: %v", taskBody["id"], list)
	}
	if devEntry == nil {
		t.Fatalf("dev session %q missing from list: %v", devBody["id"], list)
	}
	if taskEntry["taskTitle"] != "Join Me" {
		t.Errorf("task entry taskTitle = %v, want %q", taskEntry["taskTitle"], "Join Me")
	}
	if taskEntry["projectName"] == "" {
		t.Errorf("task entry projectName empty: %v", taskEntry)
	}
	if taskEntry["agentName"] == "" {
		t.Errorf("task entry agentName empty: %v", taskEntry)
	}
	if _, present := devEntry["taskTitle"]; present {
		t.Errorf("dev entry should omit taskTitle (omitempty), got %v", devEntry["taskTitle"])
	}
}

// ---------------------------------------------------------------------------
// Phase 08 subscribe endpoint (MCPSESS-04 server-side): raw PTY octets as
// application/octet-stream, duration-capped, drain-on-attach (D-02), and
// Detach-on-every-return-path (SC3 Kamacu half — T-08-05).
// ---------------------------------------------------------------------------

// TestSubscribe_Happy_ReturnsOctets is MCPSESS-04: subscribe streams real PTY
// output as application/octet-stream (not JSON, not WS), include_history=1
// delivers the ring replay, and the session stays operable after the request
// ends (a second get_session returns 200).
func TestSubscribe_Happy_ReturnsOctets(t *testing.T) {
	srv, mgr := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatal("session not in manager")
	}
	t.Cleanup(func() { sess.Stop() })

	// Drive real output so the subscribe stream has something to deliver.
	const marker = "kamacu-subscribe-marker"
	if err := sess.WriteInput([]byte("echo " + marker + "\n")); err != nil {
		t.Fatalf("write input: %v", err)
	}
	waitForOutput(t, sess, []byte(marker))

	// Subscribe with include_history=1 for a short duration.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET",
		srv.URL+"/api/sessions/"+sid+"/subscribe?duration_seconds=1&include_history=1", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscribe: status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("Content-Type = %q, want %q", ct, "application/octet-stream")
	}
	streamed, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if len(streamed) == 0 {
		t.Errorf("subscribe body empty — expected at least the ring replay")
	}
	if !bytes.Contains(streamed, []byte(marker)) {
		t.Errorf("subscribe body missing marker %q:\n%s", marker, streamed)
	}

	// Session is still operable: a follow-up get_session returns 200.
	gstatus, gbody := doJSON(t, "GET", srv.URL+"/api/sessions/"+sid, nil)
	if gstatus != http.StatusOK {
		t.Fatalf("get_session after subscribe: status = %d, want 200; body=%v", gstatus, gbody)
	}
	if gbody["status"] != "running" {
		t.Errorf("status after subscribe = %v, want %q", gbody["status"], "running")
	}
}

// TestSubscribe_UnknownID_404 is D-13: a subscribe against an unknown id
// returns 404 BEFORE writing any stream body — the bridge reads status + body.
func TestSubscribe_UnknownID_404(t *testing.T) {
	srv, _ := newSessionServer(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET",
		srv.URL+"/api/sessions/"+uuid.NewString()+"/subscribe?duration_seconds=1", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown id: status = %d, want 404", resp.StatusCode)
	}
	// Body must be the JSON error envelope, NOT a stream of octets.
	raw, _ := io.ReadAll(resp.Body)
	var errBody map[string]any
	if err := json.Unmarshal(raw, &errBody); err != nil {
		t.Fatalf("decode error body: %v\n%s", err, raw)
	}
	if errBody["error"] != "session not found" {
		t.Errorf("error = %q, want %q", errBody["error"], "session not found")
	}
}

// TestSubscribe_ClientCancel_DetachesPromptly is SC3 (T-08-05): cancelling the
// request context makes the handler return promptly (no hang), the attach is
// cleaned up (a second subscribe on the same session works), and goroutine
// count does not grow across the cycle (no leak). The production target is
// <100ms; the test asserts promptness + no-hang, not the exact latency.
func TestSubscribe_ClientCancel_DetachesPromptly(t *testing.T) {
	srv, mgr := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatal("session not in manager")
	}
	t.Cleanup(func() { sess.Stop() })

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, "GET",
		srv.URL+"/api/sessions/"+sid+"/subscribe?duration_seconds=60&include_history=1", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	// Baseline goroutine count (after the bash PTY + read goroutines settle).
	runtime.Gosched()
	time.Sleep(50 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	returned := make(chan error, 1)
	start := time.Now()
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			returned <- err
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		returned <- nil
	}()

	// Give the handler a beat to attach + start streaming.
	time.Sleep(150 * time.Millisecond)
	cancel()

	select {
	case err := <-returned:
		if err != nil {
			t.Fatalf("subscribe returned error after cancel: %v", err)
		}
		elapsed := time.Since(start)
		// Assert promptness (no hang). The production target is <100ms; allow
		// generous slack for CI scheduling — the test proves no-hang, not exact latency.
		if elapsed > 5*time.Second {
			t.Errorf("subscribe took %v to return after request cancel — expected prompt", elapsed)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("subscribe did not return within 10s of cancel — handler hung (SC3 detach leak)")
	}

	// No goroutine leak: the request-scoped handler goroutine has exited.
	deadline := time.Now().Add(2 * time.Second)
	for {
		now := runtime.NumGoroutine()
		if now <= baseline+1 { // allow 1 slack for transient ticker/timer goroutines
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("goroutine leak: baseline=%d, now=%d (expected ≤%d)", baseline, now, baseline+1)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// The attach was cleaned up: a SECOND subscribe on the same session works
	// cleanly (no queue collision; the first connID is gone from the conns map).
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	req2, err := http.NewRequestWithContext(ctx2, "GET",
		srv.URL+"/api/sessions/"+sid+"/subscribe?duration_seconds=1&include_history=1", nil)
	if err != nil {
		t.Fatalf("new second request: %v", err)
	}
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("second subscribe: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Errorf("second subscribe: status = %d, want 200 (attach not cleaned up)", resp2.StatusCode)
	}
}

// TestSubscribe_DurationCap is T-08-03: duration_seconds clamps to
// maxSubscribeDuration (300s). The test uses duration_seconds=1 to prove the
// handler returns near the requested duration (not hanging), and trusts the
// clamp logic for the cap (asserted by reading the constant, not by waiting
// 300s in CI).
func TestSubscribe_DurationCap(t *testing.T) {
	// Sanity: the constant the handler clamps to.
	if maxSubscribeDuration != 300*time.Second {
		t.Fatalf("maxSubscribeDuration = %v, want 300s", maxSubscribeDuration)
	}
	srv, mgr := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatal("session not in manager")
	}
	t.Cleanup(func() { sess.Stop() })

	// duration_seconds=1 → returns near 1s (proves the timer backstop works).
	start := time.Now()
	resp, err := http.Get(srv.URL + "/api/sessions/" + sid + "/subscribe?duration_seconds=1&include_history=1")
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	elapsed := time.Since(start)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscribe: status = %d, want 200", resp.StatusCode)
	}
	// Should return near 1s; allow generous slack. The point is it returns at
	// all (no hang), proving the timer backstop terminates the stream.
	if elapsed > 5*time.Second {
		t.Errorf("duration_seconds=1 took %v to return — expected near 1s", elapsed)
	}
}

// TestSubscribe_DrainsReplayByDefault is D-02: with no include_history, the
// ring replay is drained before live streaming. The body should NOT contain
// pre-attach output (the marker written before subscribe started) — only
// post-attach output (the marker written after).
func TestSubscribe_DrainsReplayByDefault(t *testing.T) {
	srv, mgr := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatal("session not in manager")
	}
	t.Cleanup(func() { sess.Stop() })

	// Write BEFORE subscribing — this lands in the ring (the replay that
	// include_history absent should drain).
	const preMarker = "PRE-ATTACH-MARKER"
	// Quote-split the marker so input echo cannot satisfy waitForOutput
	// before Bash has actually run the command and produced the replay.
	if err := sess.WriteInput([]byte("echo PRE-ATTACH-''MARKER\n")); err != nil {
		t.Fatalf("write pre: %v", err)
	}
	waitForOutput(t, sess, []byte(preMarker))

	// Subscribe with duration=2s, NO include_history (the default).
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET",
		srv.URL+"/api/sessions/"+sid+"/subscribe?duration_seconds=2", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer resp.Body.Close()

	// Write a NEW marker AFTER subscribe attached — this is live output that
	// MUST appear (the handler streams it after draining the replay).
	time.Sleep(100 * time.Millisecond) // let Attach register
	const postMarker = "POST-ATTACH-MARKER"
	// As above, require executed output rather than just echoed input.
	if err := sess.WriteInput([]byte("echo POST-ATTACH-''MARKER\n")); err != nil {
		t.Fatalf("write post: %v", err)
	}

	streamed, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	// D-02: the pre-attach marker should NOT appear (replay drained).
	if bytes.Contains(streamed, []byte(preMarker)) {
		t.Errorf("D-02 violation: pre-attach marker appeared in live-only stream:\n%s", streamed)
	}
	// The post-attach marker MUST appear (live output is delivered).
	if !bytes.Contains(streamed, []byte(postMarker)) {
		t.Errorf("post-attach marker missing from live stream:\n%s", streamed)
	}
}

// TestInput_Happy_WritesAndAppendsCR is the POST /api/sessions/{id}/input
// happy path: a known live session id + {"message":"echo qsf-input-marker"}
// returns 200 {"bytes_written":N} where N == len(message)+13 (the message
// wrapped in bracketed paste markers — 6 prefix bytes (ESC[200~) + body +
// 6 suffix bytes (ESC[201~) — as ONE WriteInput call, then a standalone
// "\r" submit key as a SECOND WriteInput call), AND the marker actually
// reaches the PTY —
// verified by polling the output endpoint. Proves WriteInput was called, not
// just that 200 returned. (See TestWrapInputForWrite for the byte-exact
// two-write + bracket assertion — bash's cooked-mode line discipline makes
// \r and \n indistinguishable in this round-trip, so the count is the
// load-bearing claim here, not the terminator byte nor the write split.)
func TestInput_Happy_WritesAndAppendsCR(t *testing.T) {
	srv, mgr := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatalf("session %q not in manager", sid)
	}
	t.Cleanup(func() { sess.Stop() })

	const marker = "qsf-input-marker"
	istatus, ibody := doJSON(t, "POST", srv.URL+"/api/sessions/"+sid+"/input", map[string]any{"message": "echo " + marker})
	if istatus != http.StatusOK {
		t.Fatalf("input: status = %d, want 200; body=%v", istatus, ibody)
	}
	wantBytes := len("echo "+marker) + 13 // 6 (ESC[2004) + body + 6 (ESC[2014) + 1 ("\r")
	if ibody["bytes_written"] != float64(wantBytes) {
		t.Errorf("bytes_written = %v, want %d", ibody["bytes_written"], wantBytes)
	}

	// Round-trip: the marker must appear in the PTY output (PTY echoes the
	// typed line AND echo prints it again, so Contains is sufficient).
	// D-63 baseline: 10s headroom (was 2s) — this poll has flaked twice
	// under `go test ./...` cross-package host load (17-01/17-02 deferred
	// items #2/#3; the marker arrives in well under a second when quiet).
	// The loop returns as soon as the marker appears, so the budget only
	// extends the failure path.
	deadline := time.Now().Add(10 * time.Second)
	for {
		gstatus, raw := getJSON(t, srv.URL+"/api/sessions/"+sid+"/output")
		if gstatus != http.StatusOK {
			t.Fatalf("output: status = %d, want 200; body=%s", gstatus, raw)
		}
		var env struct {
			Encoding string `json:"encoding"`
			Output   string `json:"output"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("decode envelope: %v\n%s", err, raw)
		}
		decoded, err := base64.StdEncoding.DecodeString(env.Output)
		if err != nil {
			t.Fatalf("decode base64: %v", err)
		}
		if bytes.Contains(decoded, []byte(marker)) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("marker %q never appeared in output:\n%s", marker, decoded)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestInput_UnknownID_404 mirrors getSession/stop: an unknown id returns 404
// {"error":"session not found"} — never a 500, never a 200 with empty fields.
func TestInput_UnknownID_404(t *testing.T) {
	srv, _ := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions/"+uuid.NewString()+"/input", map[string]any{"message": "hi"})
	if status != http.StatusNotFound {
		t.Fatalf("unknown id: status = %d, want 404; body=%v", status, body)
	}
	if body["error"] != "session not found" {
		t.Errorf("error = %q, want %q", body["error"], "session not found")
	}
}

// TestInput_TrailingLF_TranslatedToCR: a message already ending in "\n" has
// its LF terminator stripped, then the body is wrapped in bracketed paste
// markers and a standalone "\r" submit key written after the closing bracket
// — bytes_written == 15 for {"message":"hi\n"} (6 + "hi" (2) + 6 + "\r" (1)).
func TestInput_TrailingLF_TranslatedToCR(t *testing.T) {
	srv, mgr := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatalf("session %q not in manager", sid)
	}
	t.Cleanup(func() { sess.Stop() })

	istatus, ibody := doJSON(t, "POST", srv.URL+"/api/sessions/"+sid+"/input", map[string]any{"message": "hi\n"})
	if istatus != http.StatusOK {
		t.Fatalf("input: status = %d, want 200; body=%v", istatus, ibody)
	}
	if ibody["bytes_written"] != float64(15) {
		t.Errorf("bytes_written = %v, want 15 (\"hi\\n\" -> ESC[2004hiESC[2014 + \"\\r\")", ibody["bytes_written"])
	}
}

// TestInput_EmptyMessage_WritesBareCR: an empty message still performs BOTH
// writes — the 12-byte bracket pair (ESC[2004 + ESC[2014, back-to-back, no
// body in between), then a 1-byte "\r" submit WriteInput — a bare Enter, a
// legitimate default-prompt answer. bytes_written == 13.
func TestInput_EmptyMessage_WritesBareCR(t *testing.T) {
	srv, mgr := newSessionServer(t)

	status, body := doJSON(t, "POST", srv.URL+"/api/sessions", nil)
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d; body=%v", status, body)
	}
	sid := body["id"].(string)
	sess, ok := mgr.Get(sid)
	if !ok {
		t.Fatalf("session %q not in manager", sid)
	}
	t.Cleanup(func() { sess.Stop() })

	istatus, ibody := doJSON(t, "POST", srv.URL+"/api/sessions/"+sid+"/input", map[string]any{"message": ""})
	if istatus != http.StatusOK {
		t.Fatalf("input: status = %d, want 200; body=%v", istatus, ibody)
	}
	if ibody["bytes_written"] != float64(13) {
		t.Errorf("bytes_written = %v, want 13 (empty body -> ESC[2004ESC[2014 + \"\\r\")", ibody["bytes_written"])
	}
}

// TestWrapInputForWrite is the byte-exact regression guard for the
// POST /api/sessions/{id}/input TWO-WRITE contract. The input handler calls
// wrapInputForWrite to obtain an ORDERED pair of WriteInput payloads — the
// body wrapped in ANSI bracketed paste markers (ESC[200~<body>ESC[201~)
// first, then a single "\r" submit key — and writes them as two separate
// sess.WriteInput calls.
//
// Raw-mode TUIs (Claude Code via Ink, opencode, anything readline/bubbletea-
// based with bracketed paste enabled) run a heuristic paste detector on stdin
// chunks; programmatic writes arrive at PTY-read speed and trip the
// heuristic, absorbing any embedded "\r" as paste content rather than the
// Enter key. The explicit bracketed sequence tells the TUI "this is one
// paste event", bypassing the heuristic; the trailing "\r" lands OUTSIDE the
// bracket as a standalone Enter keystroke that submits the captured paste.
// This is the canonical "paste and submit" sequence. (Iterative diagnosis:
// 260728-s5a set the "\r" submit key, 260728-sm5 split the two writes,
// 260728-t4c added the bracketed wrap — the deterministic fix.)
//
// This pure-function assertion is the load-bearing guard: it fails loudly if
// the write shape ever reverts to one combined call, if the submit key
// reverts to "\n", OR if the bracketed paste wrap is dropped. The HTTP
// round-trip tests below cannot distinguish the two-write shape (nor "\r"
// from "\n" — bash's cooked-mode line discipline translates both identically
// on input) nor observe the bracket markers (bash in cooked mode echoes
// control sequences literally), so this function's return values ARE the
// byte stream that reaches the PTY, in order.
//
// The multi-byte UTF-8 case is the regression guard for the original failing
// symptom: a single combined write of a multi-byte body + "\r" was flagged as
// a paste and never submitted.
func TestWrapInputForWrite(t *testing.T) {
	const (
		pasteStart = "\x1b[200~" // ESC[200~ — bracketed paste start (6 bytes)
		pasteEnd   = "\x1b[201~" // ESC[201~ — bracketed paste end (6 bytes)
	)
	// wantBody is the trimmed body wrapped in bracketed paste markers.
	wrap := func(s string) string { return pasteStart + s + pasteEnd }
	cases := []struct {
		name       string
		in         string
		wantBody   string
		wantSubmit string
	}{
		{"no terminator", "hello", wrap("hello"), "\r"},
		{"trailing LF", "hello\n", wrap("hello"), "\r"},
		{"trailing CR", "hello\r", wrap("hello"), "\r"},
		{"trailing CRLF", "hello\r\n", wrap("hello"), "\r"},
		{"empty message", "", wrap(""), "\r"},
		{"multi-byte UTF-8", "ping — test", wrap("ping — test"), "\r"},
		{"internal LFs preserved", "line one\nline two", wrap("line one\nline two"), "\r"},
		{"internal LFs preserved with trailing LF", "line one\nline two\n", wrap("line one\nline two"), "\r"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotBody, gotSubmit := wrapInputForWrite(tc.in)
			if gotBody != tc.wantBody {
				t.Errorf("wrapInputForWrite(%q) body = %q, want %q", tc.in, gotBody, tc.wantBody)
			}
			if gotSubmit != tc.wantSubmit {
				t.Errorf("wrapInputForWrite(%q) submit = %q, want %q", tc.in, gotSubmit, tc.wantSubmit)
			}
			// The submit key is ALWAYS exactly one byte, 0x0d — never empty,
			// never "\n", never doubled. This is the byte-exact guard against
			// either half of the two-write contract regressing.
			if len(gotSubmit) != 1 || gotSubmit[0] != '\r' {
				t.Errorf("submit key = %q (%d bytes), want exactly \"\\r\" (0x0d, 1 byte)", gotSubmit, len(gotSubmit))
			}
			// The body MUST be wrapped in the bracketed paste markers: it
			// starts with ESC[200~ and ends with ESC[201~. Dropping either
			// bracket defeats the heuristic bypass — the load-bearing fix
			// from 260728-t4c. (The delimiters are 200/201 per the xterm
			// spec; 2004 is the MODE number — the original constants used it
			// by mistake and leaked a stray '~' into readline command lines.)
			if !strings.HasPrefix(gotBody, pasteStart) {
				t.Errorf("body %q missing bracketed-paste start %q", gotBody, pasteStart)
			}
			if !strings.HasSuffix(gotBody, pasteEnd) {
				t.Errorf("body %q missing bracketed-paste end %q", gotBody, pasteEnd)
			}
			// The wrapped content must never carry a trailing terminator: that
			// would re-introduce the combined-write shape the split defeats.
			inner := strings.TrimPrefix(strings.TrimSuffix(gotBody, pasteEnd), pasteStart)
			if len(inner) > 0 && (inner[len(inner)-1] == '\n' || inner[len(inner)-1] == '\r') {
				t.Errorf("inner body %q ends with a terminator byte; wrapInputForWrite must strip it", inner)
			}
		})
	}
}

func TestAgentStartMovesOnlyTodoToInProgress(t *testing.T) {
	for _, resume := range []bool{false, true} {
		for _, initial := range []string{"todo", "snoozed", "in_progress", "in_review", "done"} {
			t.Run(fmt.Sprintf("resume=%v/%s", resume, initial), func(t *testing.T) {
				srv, _, db, globRoot, _ := newResumeServer(t)
				id, _ := worktreeTask(t, srv, "Start work")
				initialStatus := initial
				if initial == "snoozed" {
					initialStatus = "todo"
					if _, err := db.Exec(`UPDATE tasks SET snoozed_until='2099-01-01T09:00:00.000Z', snoozed_from='in_review' WHERE id=?`, id); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := db.Exec(`UPDATE tasks SET status = ?, position = 99 WHERE id = ?`, initialStatus, id); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(`INSERT INTO tasks (project_id, title, status, position)
					SELECT project_id, 'Already working', 'in_progress', -3 FROM tasks WHERE id = ?`, id); err != nil {
					t.Fatal(err)
				}
				if resume {
					stored := uuid.NewString()
					setTaskClaudeSession(t, db, id, stored)
					seedTranscript(t, globRoot, stored)
				}
				code, body := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{
					"task_id": id, "kind": "agent", "resume": resume,
				})
				if code != http.StatusCreated {
					t.Fatalf("spawn: %d %v", code, body)
				}
				var status string
				var position float64
				var entered, snoozedUntil, snoozedFrom sql.NullString
				if err := db.QueryRow(`SELECT status, position, in_progress_at, snoozed_until, snoozed_from FROM tasks WHERE id = ?`, id).Scan(&status, &position, &entered, &snoozedUntil, &snoozedFrom); err != nil {
					t.Fatal(err)
				}
				want := initial
				if initialStatus == "todo" {
					want = "in_progress"
					if !entered.Valid || position != -4 {
						t.Fatalf("transition did not stamp time and position: %v, %v", entered, position)
					}
				} else if position != 99 || entered.Valid {
					t.Fatalf("existing column was modified: position=%v entered=%v", position, entered)
				}
				if snoozedUntil.Valid || snoozedFrom.Valid {
					t.Fatal("starting work left a stale snooze timer")
				}
				if status != want {
					t.Fatalf("status = %s, want %s", status, want)
				}
			})
		}
	}
}

func TestFailedAgentStartAndShellLeaveTodoUnchanged(t *testing.T) {
	for _, kind := range []string{"agent", "bash", "failed_spawn"} {
		t.Run(kind, func(t *testing.T) {
			srv, _, db, _, _ := newResumeServer(t)
			id, _ := worktreeTask(t, srv, "Keep TODO")
			request := map[string]any{"task_id": id, "kind": kind}
			wantCode := http.StatusCreated
			if kind == "agent" {
				request["resume"] = true // No stored conversation: rejected before spawn.
				wantCode = http.StatusConflict
			}
			if kind == "failed_spawn" {
				request["kind"] = "agent"
				if _, err := db.Exec(`UPDATE tasks SET worktree_path = ? WHERE id = ?`, filepath.Join(t.TempDir(), "missing"), id); err != nil {
					t.Fatal(err)
				}
				wantCode = http.StatusInternalServerError
			}
			code, body := doJSON(t, "POST", srv.URL+"/api/sessions", request)
			if code != wantCode {
				t.Fatalf("spawn: %d %v", code, body)
			}
			var status string
			if err := db.QueryRow(`SELECT status FROM tasks WHERE id = ?`, id).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != "todo" {
				t.Fatalf("status = %s, want todo", status)
			}
		})
	}
}

func TestSessionSendDescription(t *testing.T) {
	srv, mgr, db := newAgentServer(t)
	id, _ := worktreeTask(t, srv, "First prompt")
	path := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/bash
stty -echo
printf '❯ '
IFS= read -r first
IFS= read -r second
printf '%s\n%s' "$first" "$second" > "$RECEIVED"
printf '\n✻ Thinking… (2s)\n'
while IFS= read -r more; do echo "$more" >> "$RECEIVED"; done
`
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	received := filepath.Join(t.TempDir(), "received")
	t.Setenv("RECEIVED", received)
	mgr.SetAgentConfig(session.AgentConfig{ClaudeBin: path, Token: testHookToken, BaseURL: srv.URL})
	req := map[string]any{"task_id": id, "kind": "agent", "send_description": true}
	url := srv.URL + "/api/sessions"
	if status, body := doJSON(t, "POST", url, req); status != 400 || len(mgr.List()) != 0 {
		t.Fatalf("blank description: %d %v", status, body)
	}
	const description = "Check this\n  https://example.com"
	if _, err := db.Exec("UPDATE tasks SET description=? WHERE id=?", description, id); err != nil {
		t.Fatal(err)
	}
	req["resume"] = true
	if status, body := doJSON(t, "POST", url, req); status != 400 || len(mgr.List()) != 0 {
		t.Fatalf("resume with first prompt: %d %v", status, body)
	}
	delete(req, "resume")
	status, body := doJSON(t, "POST", url, req)
	if status != 201 || body["prompt_delivery"] != "delivered" {
		t.Fatalf("start: %d %v", status, body)
	}
	sess, ok := mgr.Get(body["id"].(string))
	if !ok {
		t.Fatal("missing agent")
	}
	// The existing-session conflict takes priority even if the description
	// has since been cleared.
	if _, err := db.Exec("UPDATE tasks SET description='' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if status, body := doJSON(t, "POST", url, req); status != 409 || body["error"] != "agent session already running" {
		t.Fatalf("duplicate: %d %v", status, body)
	}
	if got, err := os.ReadFile(received); err != nil || string(got) != "\x1b[200~"+description+"\x1b[201~" || sess.Observation().Input != 1 {
		t.Fatalf("received %q, err=%v input=%d", got, err, sess.Observation().Input)
	}
}
