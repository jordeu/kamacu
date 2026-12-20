package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"kamacu/internal/tmux"
)

func TestTaskIsolationDefaultsAndHostGuard(t *testing.T) {
	srv, mgr := newTaskSessionServer(t)
	id, _ := worktreeTask(t, srv, "VM opt-in")
	info := fmt.Sprintf("%s/api/tasks/%d/isolation", srv.URL, id)
	status, initial := doJSON(t, "GET", info, nil)
	if status != 200 || initial["enabled"] != false || initial["id"] != nil {
		t.Fatalf("defaults: %d %v", status, initial)
	}
	input := map[string]any{"task_id": id}
	status, host := doJSON(t, "POST", srv.URL+"/api/sessions", input)
	if status != 201 || host["isolationId"] != nil {
		t.Fatalf("host disabled by default? %d %v", status, host)
	}
	url := srv.URL + "/api/isolation"
	setting := map[string]any{"scope": "global", "revision": 1, "enabled": true}
	if status, body := doJSON(t, "PUT", url, setting); status != 200 || body["enabled"] != true {
		t.Fatalf("enable %d %v", status, body)
	}
	if status, _ := doJSON(t, "PUT", url, setting); status != 409 {
		t.Fatalf("replayed settings: %d", status)
	}
	if status, body := doJSON(t, "POST", srv.URL+"/api/sessions", input); status != 409 || !strings.Contains(fmt.Sprint(body), "running terminals") {
		t.Fatalf("mixed launch: %d %v", status, body)
	}
	existing, _ := mgr.Get(host["id"].(string))
	exitSession(t, existing)
	for _, wire := range []map[string]any{
		{"scope": "project", "revision": 2, "id": 1, "access": map[string]any{"apiKey": "forbidden"}},
		{"scope": "global", "revision": 2, "enabled": false, "extra": "x"},
		{"scope": "project", "revision": 2, "id": 1, "access": map[string]any{"rules": []any{map[string]string{"path": "../private", "access": "edit"}}}},
	} {
		if status, body := doJSON(t, "PUT", url, wire); status != 400 {
			t.Fatalf("accepted invalid settings %d %v", status, body)
		}
	}
	t.Setenv("PATH", t.TempDir()) // fail closed even on a workstation with KVM
	for _, kind := range []string{"agent", "bash"} {
		input["kind"] = kind
		if status, body := doJSON(t, "POST", srv.URL+"/api/sessions", input); status != 409 {
			t.Fatalf("launch %q: %d %v", kind, status, body)
		}
	}
	for _, s := range mgr.ListByTask(id) {
		if s.Status == "running" {
			t.Fatal("host fallback")
		}
	}
	for _, action := range []string{"open", "stop", "discard", "changes", "review", "apply"} {
		if status, _ := doJSON(t, "POST", info+"/"+action, map[string]any{"id": uuid.NewString()}); status != 409 {
			t.Errorf("%s returned %d for unknown disk", action, status)
		}
	}
}

func TestSavedVMDraftProtectsWorktree(t *testing.T) {
	env := newCleanupEnv(t)
	repo, path := makeRepoAndWorktree(t)
	project := seedProject(t, env.db, repo)
	id := seedTask(t, env.db, project, "feature", path)
	if _, err := env.db.Exec("INSERT INTO task_machines(task_id,project_id,machine_id,working_dir,created_at,fingerprint,initialized) VALUES(?,?,?,?,'now','old',1)", id, project, uuid.NewString(), path); err != nil {
		t.Fatal(err)
	}
	for _, force := range []bool{false, true} {
		ok, reason, err := CleanupWorktreeGated(t.Context(), env.db, env.wt, env.mgr, tmux.Client{}, id, repo, path, force, force)
		if err != nil || ok || reason != savedVMReason {
			t.Fatalf("cleanup %t: %v %q %v", force, ok, reason, err)
		}
	}
	mux := http.NewServeMux()
	Routes(mux, env.db, env.wt, env.mgr, tmux.Client{})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if status, body := doJSON(t, "DELETE", fmt.Sprintf("%s/api/tasks/%d", srv.URL, id), nil); status != 409 || !strings.Contains(fmt.Sprint(body), "VM") {
		t.Fatalf("VM deletion: %d %v", status, body)
	}
	if status, body := doJSON(t, "DELETE", fmt.Sprintf("%s/api/projects/%d", srv.URL, project), map[string]bool{"force": true}); status != 409 || !strings.Contains(fmt.Sprint(body), "VM") {
		t.Fatalf("forced project deletion: %d %v", status, body)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.Exec("DELETE FROM tasks WHERE id=?", id); err == nil {
		t.Fatal("deleted task with saved disk")
	}
}
