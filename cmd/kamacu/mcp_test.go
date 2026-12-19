package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Exercise both protocol generations as a client starting the CLI would.
// Every line on stdout must be one JSON-RPC message, including after errors.
func TestMCPStdio(t *testing.T) {
	attached, detached := make(chan struct{}), make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/api/inbox/pending/changes" {
			if r.Header.Get("X-Kamacu-Session-ID") != "director" || r.Header.Get("X-Kamacu-Task-ID") != "7" || r.URL.Query().Get("since") != "41" {
				t.Error("Inbox wait did not forward the launch identity and cursor")
			}
			fmt.Fprintln(w, `{"changed":true,"next_cursor":42,"items":[{"id":"q","revision":2,"summary":"Merge?","task_id":8,"task_title":"Release","project_id":2,"project_name":"Demo"}]}`)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/sessions/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: changed\n\n")
			w.(http.Flusher).Flush()
			close(attached)
			<-r.Context().Done()
			close(detached)
			return
		}
		if r.Method != "GET" || r.URL.Path != "/api/projects" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		fmt.Fprintln(w, `[{"id":7,"name":"Demo"}]`)
	}))
	defer api.Close()
	for _, tc := range []struct {
		name             string
		modern, selected bool
	}{
		{"legacy", false, false},
		{"read-only", true, false},
		{"selected", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			modern := tc.modern
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			args := []string{"mcp", "serve"}
			if modern {
				args = append(args, "--read-only")
			}
			if tc.selected {
				args = append(args, "--tools=get_task,list_projects")
			}
			cmd := exec.CommandContext(ctx, os.Args[0], args...)
			cmd.Env = append(os.Environ(), "KAMACU_HOOK_BASE="+api.URL, "KAMACU_HOOK_TOKEN=", "KAMACU_TELEGRAM_BOT_TOKEN=", "KAMACU_TASK_ID=7", "KAMACU_SESSION_ID=director")
			input, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			output, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = input.Close()
				if err := cmd.Wait(); err != nil {
					t.Errorf("CLI exit: %v %s", err, stderr.String())
				}
			}()
			type obj = map[string]any
			writer := json.NewEncoder(input)
			reader := bufio.NewReader(output)
			meta := obj{
				"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
				"io.modelcontextprotocol/clientInfo":         obj{"name": "smoke", "version": "1"},
				"io.modelcontextprotocol/clientCapabilities": obj{},
			}
			id := 0
			call := func(method string, params obj, wantError bool) obj {
				t.Helper()
				id++
				if modern {
					params["_meta"] = meta
				}
				if err := writer.Encode(obj{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
					t.Fatal(err)
				}
				line, err := reader.ReadBytes('\n')
				if err != nil {
					t.Fatal(method, err)
				}
				if method == "tools/list" && len(line) > 64<<10 {
					t.Errorf("tools/list page is %d bytes", len(line))
				}
				var response struct {
					ID      int    `json:"id"`
					JSONRPC string `json:"jsonrpc"`
					Result  obj    `json:"result"`
					Error   obj    `json:"error"`
				}
				if err := json.Unmarshal(line, &response); err != nil || response.ID != id || response.JSONRPC != "2.0" || (response.Error != nil) != wantError {
					t.Fatalf("%s: %v %s", method, err, line)
				}
				if wantError {
					return response.Error
				}
				return response.Result
			}
			var capabilities obj
			if modern {
				result := call("server/discover", obj{}, false)
				capabilities = result["capabilities"].(obj)
				if result["supportedVersions"] == nil || result["capabilities"].(obj)["tools"] == nil {
					t.Fatal(result)
				}
			} else {
				init := call("initialize", obj{"protocolVersion": "2025-06-18", "capabilities": obj{}, "clientInfo": obj{"name": "legacy", "version": "1"}}, false)
				capabilities = init["capabilities"].(obj)
				if init["serverInfo"].(obj)["version"] != version || init["protocolVersion"] != "2025-06-18" {
					t.Fatal(init)
				}
				if err := writer.Encode(obj{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
					t.Fatal(err)
				}
			}
			resources, ok := capabilities["resources"].(obj)
			if ok == tc.selected || (ok && (resources["subscribe"] != true || resources["listChanged"] != true)) {
				t.Fatalf("unexpected resource capabilities: %v", capabilities)
			}
			names := map[string]bool{}
			page := call("tools/list", obj{}, false)
			for {
				for _, item := range page["tools"].([]any) {
					name := item.(obj)["name"].(string)
					if names[name] {
						t.Fatalf("duplicate tool %q", name)
					}
					names[name] = true
				}
				cursor, ok := page["nextCursor"]
				if !ok {
					break
				}
				page = call("tools/list", obj{"cursor": cursor}, false)
			}
			if tc.selected {
				if len(names) != 2 || !names["get_task"] || !names["list_projects"] {
					t.Fatal("wrong selected tools", names)
				}
				for _, hidden := range []string{"get_health", "delete_task"} {
					if e := call("tools/call", obj{"name": hidden}, true); e["code"] != float64(-32602) {
						t.Fatal("hidden tool accessible", hidden, e)
					}
				}
			} else if names["delete_task"] == modern || !names["wait_for_session_change"] || !names["wait_for_inbox_change"] {
				t.Fatal("read-only flag did not control tool listing")
			}
			if !tc.selected {
				result := call("tools/call", obj{"name": "wait_for_inbox_change", "arguments": obj{"since": 41}}, false)
				got, ok := result["structuredContent"].(obj)
				if !ok || got["changed"] != true || got["next_cursor"] != float64(42) {
					t.Fatal(result)
				}
			}
			if e := call("tools/call", obj{"name": "unknown_tool"}, true); e["code"] != float64(-32602) {
				t.Fatal(e)
			}
			if result := call("tools/call", obj{"name": "get_task", "arguments": obj{"task_id": 0}}, false); result["isError"] != true {
				t.Fatal(result)
			}
			if modern && !tc.selected {
				// A modern cancellation must close the upstream HTTP stream and
				// produce no reply. The next line must belong to list_projects.
				id++
				if err := writer.Encode(obj{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": obj{"name": "wait_for_session_change", "_meta": meta}}); err != nil {
					t.Fatal(err)
				}
				select {
				case <-attached:
				case <-time.After(4 * time.Second):
					t.Fatal("event stream never opened")
				}
				if err := writer.Encode(obj{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": obj{"requestId": id, "_meta": meta}}); err != nil {
					t.Fatal(err)
				}
				select {
				case <-detached:
				case <-time.After(4 * time.Second):
					t.Fatal("cancelled request still attached")
				}
			}
			result := call("tools/call", obj{"name": "list_projects", "arguments": obj{}}, false)
			structured := result["structuredContent"].(obj)["items"].([]any)
			text := result["content"].([]any)[0].(obj)["text"].(string)
			if structured[0].(obj)["name"] != "Demo" || !json.Valid([]byte(text)) || text[0] != '[' {
				t.Fatal(result)
			}
		})
	}
}

func TestMCPRejectsInvalidToolSelections(t *testing.T) {
	for _, selection := range []string{"", "list_tasks,", "unknown_tool", "get_health,delete_task"} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		cmd := exec.CommandContext(ctx, os.Args[0], "mcp", "serve", "--read-only", "--tools="+selection)
		out, err := cmd.Output()
		cancel()
		if err == nil || len(out) > 0 {
			t.Errorf("accepted invalid read-only selection %q or wrote to stdout: %v %q", selection, err, out)
		}
	}
}
