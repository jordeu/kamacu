package api

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"kamacu/internal/session"
)

func antigravityStub(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	bin := filepath.Join(dir, "agy")
	record := filepath.Join(dir, "argv")
	t.Setenv("AGY_TEST_RECORD", record)
	const script = `#!/bin/sh
case "$1" in
--version) echo "$AGY_TEST_VERSION"; exit ;;
models)
    echo 'Fetching available models...' >&2
    printf '%s\n' "$AGY_TEST_MODELS"
    exit ;;
esac
printf '%s\n' "$PWD" "$KAMACU_TASK_ID" "$KAMACU_SESSION_ID" "$KAMACU_PROJECT_CONTEXT" "$KAMACU_HOOK_BASE" "$KAMACU_HOOK_TOKEN" "$@" > "$AGY_TEST_RECORD"
if [ "$2" = "--settings" ]; then
    printf '\033]2;Antigravity %s\007' "$AGY_TEST_ID"
fi
exec cat
`
	t.Setenv("AGY_TEST_VERSION", "1.6.1")
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return bin, record
}

func TestAntigravityModelsAndManagedFlags(t *testing.T) {
	srv, _, _ := newAgentIntegrationServer(t)
	bin, _ := antigravityStub(t)
	discover := func(want int) map[string]any {
		t.Helper()
		status, out := doJSON(t, "POST", srv.URL+"/api/agents/discover-models", map[string]string{"engine": "antigravity", "command": bin})
		if status != want {
			t.Fatalf("discover %d: %v", status, out)
		}
		return out
	}
	t.Setenv("AGY_TEST_MODELS", "gemini-helium-low\tGemini Helium (Low)\ngemini-helium-high\tGemini Helium (High)\ngemini-helium-low\tDuplicate")
	if got := discover(200)["models"]; !reflect.DeepEqual(got, []any{"gemini-helium-low", "gemini-helium-high"}) {
		t.Fatal(got)
	}
	for _, flag := range []string{"-c", "--continue", "--conversation=another", "--resume", "-r", "--settings", "--server", "--no-server=false", "--remote-agent", "-p", "--prompt", "-i", "--hub"} {
		if _, problem := antigravityCommand(t.Context(), []string{bin, flag}, ""); problem == nil || problem.status != 400 {
			t.Errorf("accepted %s: %v", flag, problem)
		}
	}
	for _, bad := range []string{"Please log in first", "--continue\tbad", "label here\tbad", ""} {
		t.Setenv("AGY_TEST_MODELS", bad)
		if _, err := runModelDiscovery(t.Context(), []string{bin, "models"}, "antigravity", true); err == nil {
			t.Errorf("accepted malformed catalog %q", bad)
		}
	}
	for _, version := range []string{"1.5.22", "1.6.0-beta.1", "unknown"} {
		t.Setenv("AGY_TEST_VERSION", version)
		if _, problem := antigravityCommand(t.Context(), []string{bin}, ""); problem == nil || problem.status != 409 {
			t.Fatalf("accepted version %q", version)
		}
	}
}

func TestAntigravityLaunchAndResume(t *testing.T) {
	srv, mgr, db := newAgentIntegrationServer(t)
	bin, record := antigravityStub(t)
	native := uuid.NewString()
	t.Setenv("AGY_TEST_ID", native)
	for _, key := range []string{"KAMACU_PROJECT_CONTEXT", "KAMACU_HOOK_BASE", "KAMACU_HOOK_TOKEN", "KAMACU_TASK_ID", "KAMACU_SESSION_ID"} {
		t.Setenv(key, "stale")
	}
	var agentID int64
	if err := db.QueryRow(`UPDATE agents SET command=?, models='["gemini-helium-low"]' WHERE engine='antigravity' RETURNING id`, bin).Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	project := createProject(t, srv, gitRepoWithCommit(t))
	assignProjectToAgent(t, db, project, agentID)
	task := createTask(t, srv, project, "Antigravity test")
	id := taskID(t, task)
	cwd := task["worktree_path"].(string)
	status, out := doJSON(t, "PATCH", srv.URL+"/api/tasks/"+itoa(id), map[string]string{"model": "gemini-helium-low"})
	if status != http.StatusOK {
		t.Fatal(status, out)
	}
	start := func(resume bool, want int) string {
		t.Helper()
		code, res := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"task_id": id, "kind": "agent", "resume": resume})
		if code != want {
			t.Fatalf("resume=%t: %d %v", resume, code, res)
		}
		return strID(res)
	}
	dir := t.TempDir()
	enabled := false
	mgr.SetAgentConfig(session.AgentConfig{
		Token: "test-token", BaseURL: "http://localhost:9001",
		MCPEnabled: func(engine string) (bool, error) {
			if engine != "antigravity" {
				t.Errorf("integration engine %q", engine)
			}
			return enabled, nil
		},
		ProjectContext: func(taskID int64, engine string) (string, error) {
			if taskID != id || engine != "antigravity" {
				t.Errorf("context for %d %q", taskID, engine)
			}
			if enabled {
				return dir, nil
			}
			return "", nil
		},
	})
	start(true, 409)
	sid := start(false, 201)
	want := []string{cwd, itoa(id), sid, "", "", "", "--no-server", "--settings", session.AntigravitySettings(), "--model", "gemini-helium-low"}
	if got := readArgv(t, record); !slices.Equal(got, want) {
		t.Fatalf("fresh %q, want %q", got, want)
	}
	start(false, 409)
	path := filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli", "conversations", native+".db")
	putGuidance(t, path, "native conversation")
	var saved string
	for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
		if err := db.QueryRow("SELECT COALESCE(antigravity_session_id,'') FROM tasks WHERE id=?", id).Scan(&saved); err != nil {
			t.Fatal(err)
		}
		if saved != "" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if saved != native {
		t.Fatalf("saved %q want native %q", saved, native)
	}
	// A terminal that exits after a reset must not replace the new ID.
	sess, _ := mgr.Get(sid)
	older := sess.Info()
	older.CreatedAt = older.CreatedAt.Add(-time.Hour)
	var created string
	if err := db.QueryRow("SELECT created_at FROM tasks WHERE id=?", id).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if err := saveAntigravityID(db, mgr, older, cwd, created, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := saveAntigravityID(db, mgr, sess.Info(), cwd, "previous task", uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	stopAndWait(t, mgr, sid)
	if err := mgr.Remove(sid); err != nil {
		t.Fatal(err)
	}
	if r := agentStatusForTask(t, srv, id); r["resumable"] != true {
		t.Fatal(r)
	}
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	enabled = true
	sid = start(true, 201)
	want = []string{cwd, itoa(id), sid, dir, "http://localhost:9001", "test-token", "--no-server", "--conversation", native, "--model", "gemini-helium-low"}
	if got := readArgv(t, record); !slices.Equal(got, want) {
		t.Fatalf("resume %q, want %q", got, want)
	}
	stopAndWait(t, mgr, sid)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	start(true, 409)
	if r := agentStatusForTask(t, srv, id); r["resumable"] == true {
		t.Fatal("missing conversation offered for resume")
	}
}

func TestAntigravityScratchpad(t *testing.T) {
	srv, mgr, db := newAgentIntegrationServer(t)
	bin, record := antigravityStub(t)
	native := uuid.NewString()
	t.Setenv("AGY_TEST_ID", native)
	putGuidance(t, filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli", "conversations", native+".db"), "native")
	var agentID int64
	if err := db.QueryRow("UPDATE agents SET command=? WHERE engine='antigravity' RETURNING id", bin).Scan(&agentID); err != nil {
		t.Fatal(err)
	}
	root := gitRepo(t)
	setRoot := func(path string) {
		t.Helper()
		if code, out := doJSON(t, "PUT", srv.URL+"/api/global", map[string]any{"agent_id": agentID, "root_path": path}); code != 200 {
			t.Fatal(code, out)
		}
	}
	setRoot(root)
	for _, resume := range []bool{false, true} {
		code, out := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"kind": "agent", "scope": "global", "resume": resume})
		if code != 201 {
			t.Fatal(code, out)
		}
		args := readArgv(t, record)
		if resume && !slices.Equal(args[6:], []string{"--no-server", "--conversation", native}) {
			t.Fatal(args)
		}
		if err := os.Remove(record); err != nil {
			t.Fatal(err)
		}
		var saved string
		for until := time.Now().Add(3 * time.Second); time.Now().Before(until); {
			if err := db.QueryRow("SELECT COALESCE(antigravity_session_id,'') FROM global_task").Scan(&saved); err != nil {
				t.Fatal(err)
			}
			if saved != "" {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if saved != native {
			t.Fatalf("saved %q want %q", saved, native)
		}
		stopAndWait(t, mgr, strID(out))
	}
	setRoot(gitRepo(t))
	if code, out := doJSON(t, "POST", srv.URL+"/api/sessions", map[string]any{"kind": "agent", "scope": "global", "resume": true}); code != 409 {
		t.Fatal(code, out)
	}
}

func TestAntigravitySetup(t *testing.T) {
	e := newImportEnv(t, "agy")
	s, _ := e.history(t, "antigravity", gitRepoWithCommit(t))
	p := e.preview(t, "")
	if p.Suggested != "antigravity" || len(p.Projects) != 1 || len(p.Projects[0].Sessions) != 1 || p.Projects[0].Sessions[0].Key != s.Key {
		t.Fatalf("proposal=%+v", p)
	}
	out := e.apply(t, importRequest{Sessions: []selectedSession{s}, DefaultEngine: p.Suggested, CompleteSetup: true})
	if len(out.Tasks) != 1 {
		t.Fatal(out)
	}
	if p := e.preview(t, ""); len(p.Projects) != 0 || p.AlreadyImported != 1 {
		t.Fatal(p)
	}
	var command string
	if err := e.db.QueryRow("SELECT command FROM agents WHERE is_default=1").Scan(&command); err != nil || command != "agy" {
		t.Fatal(command, err)
	}
}

func TestAntigravityBackfillRespectsCustomName(t *testing.T) {
	_, _, db := newAgentIntegrationServer(t)
	if _, err := db.Exec("UPDATE agents SET engine='custom',is_system=0,command='mine' WHERE engine='antigravity'"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := BackfillAntigravityAgent(db); err != nil {
			t.Fatal(err)
		}
	}
	var name, original string
	if err := db.QueryRow(`SELECT name,(SELECT command FROM agents WHERE name='Google Antigravity') FROM agents WHERE engine='antigravity' AND is_system=1 AND is_default=0`).Scan(&name, &original); err != nil || original != "mine" || !strings.Contains(name, "built-in") {
		t.Fatal(name, original, err)
	}
}
