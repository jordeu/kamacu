package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/time/rate"
)

func TestInvalidArgumentsNeverReachKamacu(t *testing.T) {
	var count atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
		http.Error(w, "bad request", 400)
	}))
	t.Cleanup(api.Close)
	b := &bridge{base: api.URL, client: api.Client(), token: "instance-secret"}
	client := connectTools(t, newServer("test", b), nil)
	for _, tc := range []struct{ name, args string }{
		{"get_health", `{"url":"https://example.test/"}`},
		{"get_task", `{"task_id":0}`},
		{"get_task", `{"task_id":"1"}`},
		{"get_task", `{}`},
		{"list_sessions", `{"scope":"global","task_id":1}`},
		{"start_shell", `{"scope":"global","task_id":1}`},
		{"start_shell", `{"reattach_tmux_name":"shell"}`},
		{"start_task_agent", `{"task_id":1,"resume":true,"send_description":true}`},
		{"preview_pending_check", `{"scope":"project","workspace_id":1,"statuses":["in_progress"],"terminal_states":["active"]}`},
		{"start_pending_check", `{"scope":"anywhere","project_id":1,"statuses":["in_progress"],"terminal_states":["active"]}`},
		{"start_pending_check", `{"scope":"workspace","statuses":["in_progress"],"terminal_states":["active"]}`},
		{"list_tasks", `{"project_id":2,"workspace_id":1}`},
		{"list_tasks", `{"status":[]}`},
		{"create_project", `{"repo":"example/repo","repo_path":"/tmp/local"}`},
		{"create_project", `{}`},
		{"create_project", `{"name":"  "}`},
		{"update_project", `{"project_id":1,"workspace_id":2}`},
		{"get_session_output", `{"session_id":"../settings"}`},
		{"rename_session", `{"session_id":"..","label":"A"}`},
		{"get_inbox_message", `{"question_id":"a/b"}`},
		{"wait_for_inbox_change", `{"duration_seconds":0}`},
		{"wait_for_inbox_change", `{"duration_seconds":301}`},
		{"wait_for_inbox_change", `{"since":-1}`},
		{"wait_for_inbox_change", `{"session_id":"somebody-else"}`},
		{"answer_inbox_message", `{"question_id":"q","answer":"a","option_id":"o","revision":2}`},
		{"answer_inbox_message", `{"question_id":"q","answer":"a","revision":2,"mcp":{"task_id":1,"session_id":"other"}}`},
		{"snooze_inbox_message", `{"question_id":"q","revision":1}`},
		{"clean_eligible_worktrees", `{}`},
		{"clean_eligible_worktrees", `{"targets":null}`},
		{"clean_eligible_worktrees", `{"targets":[]}`},
		{"clean_eligible_worktrees", `{"targets":[{"repo":"a","path":"b","task_id":0,"force":true}]}`},
		{"preview_worktree_cleanup", `{"dry_run":false}`},
		{"configure_telegram", `{"action":"enable","token":"model-input"}`},
		{"save_monitor_profile", `{"name":"x","backend":"codex_cli","credential_env":"not an env name"}`},
		{"get_artifact_content", `{"artifact_id":"a","revision":"r","file":"static/../secret"}`},
		{"finalize_artifact_upload", `{"task_id":0,"upload_id":"a/b"}`},
		{"publish_artifact", `{"task_id":0,"html":"x"}`},
		{"share_artifact", `{"task_id":0,"artifact_id":"a","revision":"r"}`},
		{"share_artifact", `{"task_id":0,"artifact_id":"a","revision":"r","confirm":false}`},
		{"share_artifact", `{"task_id":0,"artifact_id":"a","revision":"r","confirm":true,"bucket":"other"}`},
		{"get_artifact_share_url", `{"share_id":"link","confirm":false}`},
		{"update_artifact_share", `{"share_id":"link","artifact_id":"a","version":"1","confirm":true}`},
		{"set_artifact_share_auto_update", `{"share_id":"link","artifact_id":"a","version":"1","revision":"r","confirm":true}`},
		{"revoke_artifact_share", `{"share_id":"../a"}`},
		{"post_pr_review", `{"project_id":2,"pr_number":1,"verdict":"approve","inline_comments":[{"line":0,"path":"a","body":"X"}]}`},
		{"set_setting", `{"key":"../workspaces","value":"1"}`},
		{"resize_session", `{"session_id":"s","rows":0,"cols":80}`},
		{"send_session_keys", `{"session_id":"s","keys":""}`},
		{"subscribe_session_output", `{"session_id":"s","duration_seconds":301}`},
		{"save_notification_rules", `{"base_revision":1,"rules":[],"future_only":false}`},
		{"list_feedback", `{"session_id":"s","task_id":123}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.name, Arguments: json.RawMessage(tc.args)})
			if err != nil || !res.IsError || len(res.Content) == 0 {
				t.Errorf("%s should produce isError, got %+v %v", tc.args, res, err)
			}
		})
	}
	b2 := &bridge{client: api.Client(), base: api.URL, readOnly: true}
	ro := connectTools(t, newServer("test", b2), nil)
	for _, name := range []string{"delete_task", "send_session_keys", "start_shell", "install_update", "answer_inbox_message", "clean_eligible_worktrees", "save_monitor_profile", "publish_artifact", "share_artifact", "revoke_artifact_share", "test_monitor_profile", "unknown_tool"} {
		if _, err := ro.CallTool(t.Context(), &mcp.CallToolParams{Name: name}); err == nil {
			t.Errorf("%s should be unavailable at the protocol level", name)
		}
	}
	if count.Load() != 0 {
		t.Fatalf("%d unexpected requests", count.Load())
	}
}

func TestNoRedirectsAndNoEchoedSecrets(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed a redirect with a privileged request") }))
	t.Cleanup(target.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/artifact-uploads/valid" {
			if r.Header.Get("Authorization") != "Bearer scoped-secret" || r.Header.Get("X-Kamacu-Token") != "" || r.Header.Get("X-Extra") != "" {
				t.Error("upload must use only the scoped upload credentials")
			}
			http.Error(w, "expired scoped-secret", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("X-Kamacu-Token") != "instance-secret" {
			t.Error("wrong instance token")
		}
		switch r.URL.Path {
		case "/api/projects":
			http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
		case "/api/telegram":
			http.Error(w, "instance-secret bot-secret "+strings.Repeat("x", 20<<10), http.StatusBadRequest)
		case "/api/healthz":
			fmt.Fprint(w, `{"status":"ok","version":"1","unexpected":"instance-secret bot-secret"}`)
		case "/api/tasks/0/artifact-uploads":
			w.WriteHeader(201)
			fmt.Fprint(w, `{"upload_id":"u","upload_url":"//example.test/upload","headers":{"Authorization":"Bearer secret"}}`)
		case "/api/tasks/1/artifact-uploads":
			fmt.Fprint(w, `{"upload_id":"valid","upload_url":"/api/artifact-uploads/valid","headers":{"Authorization":"Bearer scoped-secret","X-Extra":"unexpected"}}`)
		case "/api/presence":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		default:
			t.Error(r.URL)
		}
	}))
	t.Cleanup(api.Close)
	b := &bridge{base: api.URL, token: "instance-secret", telegramToken: "bot-secret", client: api.Client()}
	client := connectTools(t, newServer("test", b), nil)
	for _, tc := range []struct {
		name   string
		args   fields
		want   string
		failed bool
	}{
		{"list_projects", nil, "HTTP 307", true},
		{"configure_telegram", fields{"action": "enable"}, "(truncated)", true},
		{"get_health", nil, "[redacted]", false},
		{"publish_artifact", fields{"task_id": 0, "title": "demo", "html": "hello"}, "unexpected artifact upload URL", true},
		{"publish_artifact", fields{"task_id": 1, "title": "demo", "html": "hello"}, "expired [redacted]", true},
		{"get_user_activity", nil, "KAMACU_HOOK_TOKEN", true},
	} {
		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if err != nil || res.IsError != tc.failed {
			t.Fatalf("%s: %+v %v", tc.name, res, err)
		}
		wire, err := json.Marshal(res)
		if err != nil || !strings.Contains(string(wire), tc.want) || len(wire) > 18<<10 {
			t.Fatalf("%s: unexpected response length %d, want %q (%v)", tc.name, len(wire), tc.want, err)
		}
		if strings.Contains(string(wire), b.token) || strings.Contains(string(wire), b.telegramToken) || strings.Contains(string(wire), "scoped-secret") {
			t.Fatalf("%s exposed a secret", tc.name)
		}
	}
}

func TestOnlyConfiguredBaseURLs(t *testing.T) {
	for _, base := range []string{"file:///etc/hosts", "//example.test", "https:///path", "not-a-url", "https://user:pass@example.test", "https://example.test?q=1", "https://example.test#frag"} {
		t.Setenv("KAMACU_HOOK_BASE", base)
		if _, err := newBridgeFromEnv(); err == nil {
			t.Errorf("accepted %q", base)
		}
	}
	t.Setenv("KAMACU_HOOK_BASE", "https://example.test/kamacu/")
	if b, err := newBridgeFromEnv(); err != nil || b.base != "https://example.test/kamacu" {
		t.Fatalf("expected trusted base path, got %v", err)
	}
}

func TestCleanupProgressAndInterruptedStream(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"total":2,"completed":1,"removed":1,"skipped":0,"done":false}`)
	}))
	t.Cleanup(api.Close)
	events := make(chan *mcp.ProgressNotificationParams, 2)
	client := connectTools(t, newServer("test", &bridge{base: api.URL, client: api.Client()}), &mcp.ClientOptions{
		ProgressNotificationHandler: func(ctx context.Context, r *mcp.ProgressNotificationClientRequest) { events <- r.Params },
	})
	req := &mcp.CallToolParams{Name: "clean_eligible_worktrees", Arguments: fields{"targets": []fields{{"repo": "r", "path": "a", "task_id": 0}, {"repo": "r", "path": "b", "task_id": 0}}}}
	req.SetProgressToken("cleanup")
	result, err := client.CallTool(t.Context(), req)
	if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, "interrupted") {
		t.Fatalf("incomplete cleanup: %+v %v", result, err)
	}
	select {
	case event := <-events:
		if event.ProgressToken != "cleanup" || event.Progress != 1 || event.Total != 2 {
			t.Fatal(event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no progress event")
	}
}

func TestRateLimitAndWireFormats(t *testing.T) {
	var count atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		fmt.Fprint(w, `[{"id":9007199254740993,"name":"Large ID"}]`)
	}))
	t.Cleanup(api.Close)
	b := &bridge{base: api.URL, client: api.Client()}
	server := newServer("test", b)
	b.limit = rate.NewLimiter(0, 1)
	client := connectTools(t, server, nil)
	req := &mcp.CallToolParams{Name: "list_projects"}
	result, err := client.CallTool(t.Context(), req)
	if err != nil || result.IsError {
		t.Fatalf("%+v %v", result, err)
	}
	text := result.Content[0].(*mcp.TextContent).Text
	row := result.StructuredContent.(fields)["items"].([]any)[0].(fields)
	if text != `[{"id":9007199254740993,"name":"Large ID"}]` || row["id"] != json.Number("9007199254740993") {
		t.Errorf("lost text or numeric precision: %s %v", text, row)
	}
	result, err = client.CallTool(t.Context(), req)
	if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, "rate limit") || count.Load() != 1 {
		t.Errorf("rate limit failed: %v %v", result, err)
	}
}

func TestSessionWaitReleasesCapacity(t *testing.T) {
	attached := make(chan struct{})
	detached := make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/sessions/events":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: changed\n\n: heartbeat\n\n")
			w.(http.Flusher).Flush()
			close(attached)
			<-r.Context().Done()
			close(detached)
		case "/api/healthz":
			fmt.Fprint(w, `{"status":"ok","version":"1"}`)
		default:
			t.Error(r.URL)
		}
	}))
	t.Cleanup(api.Close)
	b := &bridge{base: api.URL, client: api.Client()}
	server := newServer("test", b)
	b.inFlight = make(chan struct{}, 1)
	client := connectTools(t, server, nil)
	type result struct {
		response *mcp.CallToolResult
		err      error
	}
	done := make(chan result, 1)
	go func() {
		r, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "wait_for_session_change", Arguments: fields{"duration_seconds": 1}})
		done <- result{r, err}
	}()
	select {
	case <-attached:
	case <-time.After(4 * time.Second):
		t.Fatal("event stream never attached")
	}
	req := &mcp.CallToolParams{Name: "get_health"}
	if res, err := client.CallTool(t.Context(), req); err != nil || !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "too many active") {
		t.Fatalf("concurrency limit: %v %v", res, err)
	}
	select {
	case r := <-done:
		if r.err != nil || r.response.IsError || r.response.StructuredContent.(fields)["changed"] != false {
			t.Fatalf("initial connection or heartbeat treated as a change: %v %v", r.response, r.err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("event stream exceeded deadline")
	}
	select {
	case <-detached:
	case <-time.After(4 * time.Second):
		t.Fatal("event stream did not detach")
	}
	if res, err := client.CallTool(t.Context(), req); err != nil || res.IsError {
		t.Fatalf("capacity was not released: %v %v", res, err)
	}
}
