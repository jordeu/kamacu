package isolation

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// No outbound requests, provider configuration, or real account is used.
// Send the agent's real request through the guest relay and the host broker.
func mockResponse(media, body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {media}}, Body: io.NopCloser(strings.NewReader(body))}
}

func events(items ...string) *http.Response {
	var buf strings.Builder
	for _, item := range items {
		var e struct{ Type string }
		_ = json.Unmarshal([]byte(item), &e)
		if e.Type != "" {
			fmt.Fprintf(&buf, "event: %s\n", e.Type)
		}
		fmt.Fprintf(&buf, "data: %s\n\n", item)
	}
	return mockResponse("text/event-stream", buf.String())
}

func providerResponse(engine string) *http.Response {
	switch engine {
	case "claude":
		return events(
			`{"type":"message_start","message":{"id":"msg_demo","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"fixture-ok"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":3}}`,
			`{"type":"message_stop"}`)
	case "codex":
		return events(
			`{"type":"response.created","response":{"id":"resp_demo","object":"response","status":"in_progress","created_at":1785200000,"model":"gpt-5.4","output":[]}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_demo","type":"message","status":"in_progress","role":"assistant","content":[]}}`,
			`{"type":"response.content_part.added","output_index":0,"content_index":0,"item_id":"msg_demo","part":{"type":"output_text","text":"","annotations":[]}}`,
			`{"type":"response.output_text.delta","output_index":0,"content_index":0,"item_id":"msg_demo","delta":"fixture-ok"}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"msg_demo","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"fixture-ok","annotations":[]}]}}`,
			`{"type":"response.completed","response":{"id":"resp_demo","object":"response","status":"completed","created_at":1785200000,"model":"gpt-5.4","output":[],"usage":{"input_tokens":11,"output_tokens":3,"total_tokens":14}}}`)
	default:
		return events(
			`{"id":"chatcmpl-demo","object":"chat.completion.chunk","created":1785200000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"fixture-ok"},"finish_reason":null}]}`,
			`{"id":"chatcmpl-demo","object":"chat.completion.chunk","created":1785200000,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`, "[DONE]")
	}
}

func TestSmolVMAgents(t *testing.T) {
	if *testBinary == "" {
		t.Skip("requires explicit Linux SmolVM opt-in")
	}
	for _, engine := range []string{"claude", "codex", "pi", "opencode"} {
		t.Run(engine, func(t *testing.T) {
			if _, err := installed(engine); err != nil {
				t.Skip(err)
			}
			m, repo := fixture(t)
			if err := os.WriteFile(filepath.Join(repo, "source.txt"), []byte("only-in-the-guest-2547\n"), 0644); err != nil {
				t.Fatal(err)
			}
			m.helper = *testBinary

			ctx := t.Context()
			if _, err := m.db.Exec("UPDATE tasks SET agent_id=(SELECT id FROM agents WHERE engine=? AND is_system=1) WHERE id=1", engine); err != nil {
				t.Fatal(err)
			}
			on := true
			if err := Save(ctx, m.db, Change{Revision: 1, Scope: "project", ID: 1, Enabled: &on, Access: Access{Model: true, GitHub: true}}); err != nil {
				t.Fatal(err)
			}
			p, err := Resolve(ctx, m.db, 1)
			if err != nil || p.Engine != engine {
				t.Fatalf("agent resolution %s %v", p.Engine, err)
			}
			c := connections{Engine: engine, Model: "gpt-4o", Key: "host-model-canary"}
			if engine == "claude" {
				c.Model = "claude-sonnet-4-6"
			}
			if engine == "codex" {
				c.Model = "gpt-5.4"
			}
			g := &c.GitHub
			g.Repository, g.Number, g.Head, g.Token = "test/local", 42, strings.Repeat("a", 40), "host-gh-canary"
			if err := os.MkdirAll(filepath.Join(m.root, "connections"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := writeJSON(filepath.Join(m.root, "connections", p.connectionFile()), c); err != nil {
				t.Fatal(err)
			}
			var seen, read, advanced atomic.Bool
			m.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "api.github.com" && req.Header.Get("Authorization") == "Bearer "+g.Token && req.Method == http.MethodGet {
					switch req.URL.RequestURI() {
					case "/repos/test/local/pulls/42":
						head := g.Head
						if advanced.Load() {
							head = strings.Repeat("b", 40)
						}
						return mockResponse("application/json", `{"number":42,"state":"open","head":{"sha":"`+head+`"},"body":"hidden-body"}`), nil
					case "/repos/test/local/commits/" + g.Head + "/check-runs?per_page=100":
						return mockResponse("application/json", `{"total_count":1,"check_runs":[{"name":"compile","status":"completed","conclusion":"success","output":{"summary":"hidden-logs"}}]}`), nil
					case "/repos/test/local/commits/" + g.Head + "/status?per_page=100":
						return mockResponse("application/json", `{"total_count":1,"statuses":[{"context":"build","state":"success"}]}`), nil
					}
				}
				uri := "https://api.openai.com/v1/chat/completions"
				authenticated := req.Header.Get("Authorization") == "Bearer "+c.Key
				if engine == "codex" {
					uri = "https://api.openai.com/v1/responses"
				}
				if engine == "claude" {
					uri = "https://api.anthropic.com/v1/messages"
					authenticated = req.Header.Get("x-api-key") == c.Key
				}
				if req.URL.String() != uri || !authenticated {
					return nil, fmt.Errorf("unexpected provider request")
				}
				data, _ := io.ReadAll(req.Body)
				var payload struct {
					Tools []any
				}
				_ = json.Unmarshal(data, &payload)
				if len(payload.Tools) > 0 && strings.Contains(string(data), "kamacu-ping") && !strings.Contains(string(data), "host-model-canary") {
					if !seen.Swap(true) {
						return readFixture(engine), nil
					}
					if strings.Contains(string(data), "only-in-the-guest-2547") {
						read.Store(true)
					}
				}
				return providerResponse(engine), nil
			})}
			t.Cleanup(func() {
				r, _ := m.record(context.Background(), 1)
				if r.ID != "" {
					if err := m.Discard(context.Background(), 1, r.ID); err != nil {
						t.Error(err)
					}
				}
			})
			launch, err := m.Launch(ctx, p, true, false)
			if err != nil {
				t.Fatal(err)
			}
			x, _ := m.active.Load(int64(1))
			v := x.(*machine)
			gh := func(args string) ([]byte, error) {
				return v.run(ctx, "exec", "--stream", "--", "/bin/su", "-s", "/bin/sh", "-c", "/opt/tools/bin/gh "+args, "worker")
			}
			out, err := gh("pr view 42 --json number,state,headRefOid")
			if err != nil || !strings.Contains(string(out), "OPEN") || strings.Contains(string(out), g.Token) || strings.Contains(string(out), "hidden-body") {
				t.Fatalf("gh view: %.200s %v", out, err)
			}
			if engine == "claude" {
				out, err = gh("pr checks 42 --json name,state")
				if err != nil || !strings.Contains(string(out), "compile") || !strings.Contains(string(out), "build") || strings.Contains(string(out), "hidden-logs") {
					t.Fatalf("gh checks: %.200s %v", out, err)
				}
				advanced.Store(true)
				if _, err = gh("pr checks 42 --json name,state"); err == nil {
					t.Error("allowed a changed head")
				}
				if _, err = gh("pr view 43 --json number,state,headRefOid"); err == nil {
					t.Error("allowed another PR")
				}
			}
			probe, cancel := context.WithTimeout(ctx, 32*time.Second)
			defer cancel()
			out, err = v.guest(probe, "run", engine, c.Model, "probe", launch.Conversation, "1")
			if err != nil || !read.Load() || !seen.Load() || !strings.Contains(string(out), "fixture-ok") || strings.Contains(string(out), c.Key) {
				t.Fatalf("agent connected=%t output=%.380s err=%v", seen.Load(), out, err)
			}
		})
	}
}

// Ask each real CLI to read a unique value through its native tool. This
// catches failures (e.g. missing Codex sandbox resources) that a text-only
// completion would miss.
func readFixture(engine string) *http.Response {
	switch engine {
	case "claude":
		return events(
			`{"type":"message_start","message":{"id":"msg_read","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_read","name":"Read","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"file_path\":\"/storage/workspace/source.txt\"}"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":9}}`,
			`{"type":"message_stop"}`)
	case "codex":
		return events(
			`{"type":"response.created","response":{"id":"resp_first","object":"response","status":"in_progress","created_at":1785200000,"model":"gpt-5.4","output":[]}}`,
			`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc_read","type":"function_call","status":"in_progress","name":"exec_command","call_id":"call_read","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_read","delta":"{\"cmd\":\"cat /storage/workspace/source.txt\",\"login\":false}"}`,
			`{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_read","arguments":"{\"cmd\":\"cat /storage/workspace/source.txt\",\"login\":false}"}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"id":"fc_read","type":"function_call","status":"completed","name":"exec_command","call_id":"call_read","arguments":"{\"cmd\":\"cat /storage/workspace/source.txt\",\"login\":false}"}}`,
			`{"type":"response.completed","response":{"id":"resp_first","object":"response","status":"completed","created_at":1785200000,"model":"gpt-5.4","output":[],"usage":{"input_tokens":11,"output_tokens":9,"total_tokens":20}}}`)
	default:
		key := "path"
		if engine == "opencode" {
			key = "filePath"
		}
		return events(
			`{"id":"chatcmpl-read","object":"chat.completion.chunk","created":1785200000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_read","type":"function","function":{"name":"read","arguments":"{\"`+key+`\":\"/storage/workspace/source.txt\"}"}}]},"finish_reason":null}]}`,
			`{"id":"chatcmpl-read","object":"chat.completion.chunk","created":1785200000,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]")
	}
}
