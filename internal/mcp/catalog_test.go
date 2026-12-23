package mcp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/time/rate"
)

func connectTools(t *testing.T, s *mcp.Server, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := s.Connect(t.Context(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	c := mcp.NewClient(&mcp.Implementation{Name: "catalog-test", Version: "1"}, opts)
	cs, err := c.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func catalog(t *testing.T, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	tools := map[string]*mcp.Tool{}
	last := ""
	for tool, err := range cs.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if tool.OutputSchema == nil || tool.Name <= last || tool.Description == "" || tool.Annotations == nil ||
			tool.Annotations.DestructiveHint == nil || tool.Annotations.OpenWorldHint == nil {
			t.Fatalf("unordered or incomplete tool %q after %q", tool.Name, last)
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok || schema["type"] != "object" || schema["additionalProperties"] != false {
			t.Errorf("%s input must be a closed object: %v", tool.Name, tool.InputSchema)
		}
		tools[tool.Name] = tool
		last = tool.Name
	}
	return tools
}

// Build a matcher from the actual HTTP route patterns, independently of the
// MCP registrations. New routes need an exercised tool or a documented reason
// why they belong only to another transport or client.
func apiPatterns(t *testing.T) (*http.ServeMux, map[string]bool) {
	t.Helper()
	files, err := filepath.Glob("../api/*.go")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, "../../cmd/kamacu/serve.go")
	mux := http.NewServeMux()
	uncovered := map[string]bool{}
	re := regexp.MustCompile(`\.Handle(?:Func)?\(\s*"([A-Z]+ /api/[^"]+)"`)
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range re.FindAllStringSubmatch(string(src), -1) {
			pattern := match[1]
			if !uncovered[pattern] {
				mux.HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {})
				uncovered[pattern] = true
			}
		}
	}
	return mux, uncovered
}

type httpCall struct {
	method, uri, body string
}

func (call httpCall) check(t *testing.T, want httpCall) {
	t.Helper()
	if call.method != want.method || call.uri != want.uri {
		t.Errorf("got %s %s, want %s %s", call.method, call.uri, want.method, want.uri)
	}
	if call.body == want.body {
		return
	}
	var got, expected any
	if json.Unmarshal([]byte(call.body), &got) != nil || json.Unmarshal([]byte(want.body), &expected) != nil || !reflect.DeepEqual(got, expected) {
		t.Errorf("got body %q, want %q", call.body, want.body)
	}
}

func catalogHandler(t *testing.T, requests chan<- httpCall) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		requests <- httpCall{r.Method, r.URL.RequestURI(), string(body)}
		if r.URL.Path == "/api/artifact-uploads/u" {
			if r.Header.Get("Authorization") != "Bearer scoped" || r.Header.Get("X-Kamacu-Token") != "" || r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Error("PUT must use only the scoped upload credentials")
			}
			w.WriteHeader(204)
			return
		}
		if r.Header.Get("X-Kamacu-Token") != "instance-secret" || len(body) > 0 && r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s missing bridge credentials or incorrect content type", r.URL)
		}
		if (strings.HasPrefix(r.URL.Path, "/api/agent-feedback/") || r.URL.Path == "/api/inbox/pending/changes" || (r.URL.Path == "/api/context/policy" && r.Method == "PUT")) != (r.Header.Get("X-Kamacu-Session-ID") == "s" && r.Header.Get("X-Kamacu-Task-ID") == "3") {
			t.Error("incorrect scope for feedback identity")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/assistant", "PUT /api/assistant":
			fmt.Fprint(w, `{"agent":{"id":2},"prompts":{"2":"/voice"}}`)
		case "GET /api/assistant/context", "PUT /api/assistant/context":
			fmt.Fprint(w, `{"items":[],"selected":[],"revision":"r","use_defaults":false,"instructions":""}`)
		case "GET /api/frontends":
			fmt.Fprint(w, "[]")
		case "GET /api/frontends/tab", "POST /api/frontends/tab/control":
			fmt.Fprint(w, `{"client_id":"tab","name":"Laptop","route":"/inbox"}`)
		case "GET /api/context/sources":
			fmt.Fprint(w, `{"items":[],"revision":"r","total":0}`)
		case "GET /api/context/skill":
			fmt.Fprint(w, `{"source_id":"global/skill/a","content_revision":"v","text":"Hello","truncated":false}`)
		case "GET /api/context/policy":
			fmt.Fprint(w, `{"scope":"global","revision":"r","entries":[]}`)
		case "POST /api/context/policy/preview", "PUT /api/context/policy":
			fmt.Fprint(w, `{"policy":{},"affected":[]}`)
		case "PUT /api/tasks/3/context/recurrence":
			fmt.Fprint(w, `{"task_id":3,"next_dynamic_context":[]}`)
		case "GET /api/healthz":
			fmt.Fprint(w, `{"status":"ok","version":"1"}`)
		case "GET /api/sessions/events":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: changed\n\n: heartbeat\n\ndata: changed\n\n")
		case "GET /api/sessions/s/output":
			fmt.Fprint(w, `{"encoding":"base64","output":"eA==","bytes":1}`)
		case "GET /api/sessions/s/subscribe":
			fmt.Fprint(w, "x")
		case "GET /api/sessions/s", "POST /api/sessions", "PATCH /api/sessions/s":
			fmt.Fprint(w, `{"id":"s","status":"running"}`)
		case "POST /api/sessions/s/input", "POST /api/sessions/s/keys":
			fmt.Fprint(w, `{"bytes_written":2}`)
		case "GET /api/projects/2/pull-requests":
			fmt.Fprint(w, `{"state":"ok","prs":[],"reviewed":[]}`)
		case "GET /api/artifact-content/a/rev/assets/test file.js":
			if r.Header.Get("Range") != "bytes=0-40" {
				t.Error("missing artifact range")
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(206)
			fmt.Fprint(w, "value")
		case "POST /api/tasks/0/artifact-uploads", "POST /api/tasks/3/artifacts/a/uploads":
			w.WriteHeader(201)
			fmt.Fprint(w, `{"upload_id":"u","upload_url":"/api/artifact-uploads/u","method":"PUT","headers":{"Authorization":"Bearer scoped"},"expires_at":100}`)
		case "POST /api/tasks/0/artifact-uploads/u/finalize", "PATCH /api/tasks/3/artifacts/a":
			fmt.Fprint(w, `{"id":"a","revision":"rev","title":"Report","task_id":0}`)
		case "GET /api/artifact-shares":
			fmt.Fprint(w, "[]")
		case "POST /api/artifact-shares/link/url":
			fmt.Fprint(w, `{"url":"https://viewer.example/s/#secret"}`)
		case "PUT /api/artifact-shares/link":
			fmt.Fprint(w, `{"id":"link","revision":"rev","version":"2"}`)
		case "PUT /api/artifact-shares/link/auto-update":
			w.WriteHeader(http.StatusNoContent)
		case "POST /api/tasks/3/artifacts/a/shares":
			fmt.Fprint(w, `{"id":"link","revision":"rev","url":"https://viewer.example/s/#secret"}`)
		case "POST /api/worktrees/clean-eligible":
			if r.URL.Query().Get("dry_run") == "1" {
				fmt.Fprint(w, `{"items":[]}`)
				return
			}
			fmt.Fprintln(w, `{"total":1,"completed":0,"removed":0,"skipped":0,"done":false}`)
			fmt.Fprintln(w, `{"total":1,"completed":1,"removed":1,"skipped":0,"done":true}`)
		case "GET /api/workspaces", "GET /api/projects", "GET /api/tasks", "GET /api/projects/2/tasks", "GET /api/sessions", "GET /api/tasks/0/artifacts", "GET /api/agents", "GET /api/agents/status", "GET /api/integrations", "GET /api/notifications/rules", "GET /api/projects/2/context", "GET /api/notifications/sources", "GET /api/notifications/repair", "GET /api/inbox/tasks/0/completions", "GET /api/inbox/catch-up":
			fmt.Fprint(w, "[]")
		case "GET /api/inbox", "GET /api/inbox/q/history", "GET /api/notifications":
			fmt.Fprint(w, `{"items":[],"pending_count":0,"has_more":false}`)
		case "GET /api/inbox/pending/changes":
			fmt.Fprint(w, `{"items":[],"changed":false,"next_cursor":12}`)
		case "GET /api/tasks/3", "POST /api/projects/2/tasks", "PATCH /api/tasks/3", "POST /api/tasks/3/worktree":
			fmt.Fprint(w, `{"id":3,"project_id":2,"title":"Fix","status":"todo"}`)
		case "GET /api/tasks/3/diff":
			fmt.Fprint(w, `{"base":"main","mergeBase":"abcd","files":[],"totals":{"files":0}}`)
		case "GET /api/tasks/3/diff/content":
			fmt.Fprint(w, `{"mergeBase":"abcd","reviewHash":"v","oldText":null,"newText":"abc","status":"new"}`)
		case "PUT /api/tasks/3/diff/viewed", "POST /api/sessions/s/resize":
			w.WriteHeader(http.StatusNoContent)
		default:
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			fmt.Fprint(w, `{}`)
		}
	}
}

func TestCatalogCoversAPI(t *testing.T) {
	mux, uncovered := apiPatterns(t)
	total := len(uncovered)
	calls := make(chan httpCall, 8)
	api := httptest.NewServer(catalogHandler(t, calls))
	t.Cleanup(api.Close)
	b := &bridge{base: api.URL, token: "instance-secret", telegramToken: "bot-secret", taskID: 3, sessionID: "s", client: api.Client()}
	server := newServer("1", b)
	b.limit.SetLimit(rate.Inf)
	client := connectTools(t, server, nil)
	tools := catalog(t, client)
	ro := catalog(t, connectTools(t, newServer("1", &bridge{client: api.Client(), readOnly: true}), nil))

	data, err := os.ReadFile("testdata/requests.txt")
	if err != nil {
		t.Fatal(err)
	}
	covered := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 3 || len(parts) > 5 {
			t.Fatalf("invalid fixture %q", line)
		}
		name := parts[0]
		t.Run(name, func(t *testing.T) {
			tool := tools[name]
			if tool == nil {
				t.Fatalf("missing tool %s", name)
			}
			covered[name] = true
			wantRead := parts[1] == "GET" || name == "preview_context_policy" || name == "preview_worktree_cleanup" || name == "preview_pending_check" || name == "list_feedback" || name == "refresh_task_pr_status"
			if tool.Annotations.ReadOnlyHint != wantRead || (ro[name] != nil) != wantRead || wantRead && *tool.Annotations.DestructiveHint {
				t.Errorf("incorrect read-only metadata or availability for %s", name)
			}
			params := &mcp.CallToolParams{Name: name}
			if len(parts) > 3 {
				params.Arguments = json.RawMessage(parts[3])
			}
			want := []httpCall{{method: parts[1], uri: parts[2]}}
			if len(parts) > 4 {
				want[0].body = parts[4]
				if parts[4] == "=" {
					want[0].body = parts[3]
				}
			}
			switch name {
			case "subscribe_session_output":
				want = append(want, httpCall{"GET", "/api/sessions/s", ""})
			case "publish_artifact":
				want = append(want, httpCall{"PUT", "/api/artifact-uploads/u", "<p>é</p>"}, httpCall{"POST", "/api/tasks/0/artifact-uploads/u/finalize", ""})
			}
			res, err := client.CallTool(t.Context(), params)
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError || len(res.Content) != 1 || res.StructuredContent == nil {
				wire, _ := json.Marshal(res)
				t.Errorf("unexpected result: %s", wire)
			}
			for len(calls) > 0 {
				call := <-calls
				if len(want) == 0 {
					t.Errorf("unexpected extra request %+v", call)
					continue
				}
				call.check(t, want[0])
				want = want[1:]
				_, pattern := mux.Handler(httptest.NewRequest(call.method, call.uri, nil))
				if pattern == "" {
					t.Errorf("no Kamacu API handler for %s %s", call.method, call.uri)
				}
				delete(uncovered, pattern)
			}
			if len(want) > 0 {
				t.Errorf("missing requests %+v", want)
			}
		})
	}
	// Isolation controls are reserved for the trusted UI. Guard against
	// accidentally adding an MCP tool that grants access or applies files.
	for _, route := range []string{
		"GET /api/isolation",
		"GET /api/isolation/runtime",
		"PUT /api/isolation",
		"GET /api/tasks/{id}/isolation",
		"POST /api/tasks/{id}/isolation/{action}",
	} {
		if !uncovered[route] {
			t.Errorf("expected a UI-only isolation route: %s", route)
		}
		delete(uncovered, route)
	}
	for name := range tools {
		if !covered[name] {
			t.Errorf("missing request fixture for %s", name)
		}
	}
	for route, reason := range map[string]string{
		"GET /api/artifact-sharing":            "only the board can inspect the cloud server setting",
		"PUT /api/artifact-sharing":            "only the board can choose the cloud server",
		"GET /api/artifact-sharing/overview":   "private account details are board-only",
		"POST /api/artifact-sharing/code":      "only the board can request sign-in mail",
		"POST /api/artifact-sharing/session":   "only the board can sign in to a Kamacu account",
		"DELETE /api/artifact-sharing/session": "only the board can sign out of a Kamacu account",
		"POST /api/tasks/{id}/open-ide":        "requires an interactive local browser on the server desktop",
		"POST /api/assistant/voice/restart":    "reserved for the companion holding the live audio connection",
		"POST /api/presence/heartbeat":         "browser activity must never be impersonated",
		"GET /api/frontends/ws":                "only browser tabs register for commands",
		"POST /api/hooks/sessions/{id}":        "reserved for CLI lifecycle callbacks",
		"GET /api/sessions/{id}/ws":            "interactive transport covered by output, keys and resize tools",
	} {
		if !uncovered[route] {
			t.Errorf("obsolete route exception %s (%s)", route, reason)
		}
		delete(uncovered, route)
	}
	for route := range uncovered {
		t.Errorf("missing MCP coverage for %s", route)
	}
	t.Logf("%d tools (%d read-only), %d API patterns", len(tools), len(ro), total)
}
