package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSessionImportTools(t *testing.T) {
	requests := make(chan map[string]any, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.RequestURI() == "/api/session-import?days=14&limit=50" {
			w.Write([]byte(`{"projects":[]}`))
			return
		}
		if r.Method == "GET" && r.URL.RequestURI() == "/api/session-import?limit=20&offset=60" {
			w.Write([]byte(`{"projects":[],"next_offset":80}`))
			return
		}
		if r.Method != "POST" || r.URL.RequestURI() != "/api/session-import" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(404)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		requests <- payload
		w.Write([]byte(`{"tasks":[{"task_id":42}]}`))
	}))
	defer srv.Close()
	ctx := t.Context()
	server := mcp.NewServer(&mcp.Implementation{Name: "server", Version: "test"}, nil)
	registerTools(server, &bridge{base: srv.URL, client: srv.Client()})
	a, b := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "test"}, nil)
	cs, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(name string, args map[string]any) string {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s %v %+v", name, err, res)
		}
		return res.Content[0].(*mcp.TextContent).Text
	}
	if got := call("list_recent_sessions", map[string]any{"days": 14}); got != `{"projects":[]}` {
		t.Fatal(got)
	}
	if got := call("list_recent_sessions", map[string]any{"limit": 20, "offset": 60}); got != `{"projects":[],"next_offset":80}` {
		t.Fatal(got)
	}
	call("import_session", map[string]any{"engine": "antigravity", "session_id": "08a33093-9b73-4738-8ee3-33086cf2d851"})
	if item := (<-requests)["sessions"].([]any)[0].(map[string]any); item["engine"] != "antigravity" {
		t.Fatal(item)
	}
	for _, k := range []string{"task_id", "workspace_id"} {
		got := call("import_session", map[string]any{"engine": "opencode", "session_id": "ses_abc", k: 42})
		if got != `{"tasks":[{"task_id":42}]}` {
			t.Fatal(got)
		}
		payload := <-requests
		items := payload["sessions"].([]any)
		item := items[0].(map[string]any)
		if len(items) != 1 || item["engine"] != "opencode" || item["session_id"] != "ses_abc" || payload[k] != float64(42) {
			t.Errorf("wrong payload %+v", payload)
		}
	}
}
