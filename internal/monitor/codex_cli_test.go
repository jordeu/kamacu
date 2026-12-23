package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hinshun/vt10x"

	"kamacu/internal/inbox"
	"kamacu/internal/session"
)

// TestCodexQueueCLI exercises the installed CLI's actual rollout writer and
// question editor. Only the model is simulated. Never read a user's Codex
// configuration, credentials or conversations, even for model discovery.
func TestCodexQueueCLI(t *testing.T) {
	if _, err := exec.LookPath("codex"); err != nil {
		if os.Getenv("KAMACU_CODEX_TEST") == "1" {
			t.Fatal("Codex CLI required:", err)
		}
		t.Skip("codex is not installed")
	}
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", home)
	write := func(name, text string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(home, name)
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// The catalog enables the same async tool that is offered to a real model.
	catalog := write("models.json", `{"models":[{
		"slug":"test-codex","display_name":"Test","base_instructions":"Ask the user a question.",
		"supported_reasoning_levels":[],"shell_type":"shell_command","visibility":"list",
		"supported_in_api":true,"priority":1,"support_verbosity":false,
		"truncation_policy":{"mode":"bytes","limit":10000},
		"experimental_supported_tools":["request_user_input_async"]
	}]}`, 0600)
	url, replied := codexQueueProvider(t)
	write("config.toml", fmt.Sprintf(`model = "test-codex"
model_provider = "local_test"
model_catalog_json = %q
check_for_update_on_startup = false
[model_providers.local_test]
name = "Test"
base_url = %q
wire_api = "responses"
[projects.%q]
trust_level = "trusted"
`, catalog, url+"/v1", cwd), 0600)
	// Session.Spawn normally inherits the server environment. Pass through
	// only the variables the installed binary and its terminal need.
	agent := write("agent", `#!/bin/sh
exec env -i HOME="$HOME" CODEX_HOME="$CODEX_HOME" PATH="$PATH" TERM="$TERM" LANG=C.UTF-8 codex "$@"
`, 0700)
	versionCtx, cancelVersion := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelVersion()
	version, err := exec.CommandContext(versionCtx, agent, "--version").Output()
	if err != nil {
		t.Fatalf("codex --version: %v: %s", err, version)
	}
	t.Log(strings.TrimSpace(string(version)))
	s, sess := startCodexMonitor(t, cwd, false, agent, "--no-daemon", "-a", "never", "-s", "read-only", "Ask about the report")
	if err := sess.Resize(115, 30, false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	defer func() { cancel(); <-done }()

	// Answer terminal startup queries just as an attached xterm would.
	out := sess.Attach("test")
	defer sess.Detach("test")
	var reports bytes.Buffer
	terminal := vt10x.New(vt10x.WithSize(115, 30), vt10x.WithWriter(&reports))
	send := func(keys string) {
		t.Helper()
		if err := sess.WriteInput([]byte(keys)); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(count int, rendered string) []inbox.Question {
		t.Helper()
		timeout := time.NewTimer(8 * time.Second)
		defer timeout.Stop()
		tick := time.NewTicker(30 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case chunk, ok := <-out:
				if !ok {
					t.Fatalf("Codex exited early:\n%s", sess.Observation().Screen)
				}
				_, _ = terminal.Write(chunk)
				if reports.Len() != 0 {
					send(reports.String())
					reports.Reset()
				}
			case <-tick.C:
				page, err := s.Inbox.ListWithOrder(ctx, nil, false, 0, true)
				if err != nil {
					t.Fatal(err)
				}
				// Question titles can also appear earlier in the transcript.
				_, queue, visible := strings.Cut(sess.Observation().Screen, "Queued follow-up inputs")
				if len(page.Items) == count && visible == (count > 0) && strings.Contains(queue, rendered) {
					return page.Items
				}
			case <-timeout.C:
				page, _ := s.Inbox.List(ctx, nil, false, 0)
				t.Fatalf("wanted %d pending and %q in the Codex queue, got %d pending in session %s:\n%s",
					count, rendered, len(page.Items), sess.Info().Status, sess.Observation().Screen)
			}
		}
	}

	items := wait(3, " to answer")
	first, second, third := items[0], items[1], items[2]
	if first.Origin != "codex" || first.SessionID != sess.Info().ID || first.TaskID != 1 ||
		first.Question != "Which format should I use?" || len(first.Options) != 2 ||
		first.Options[0].Label != "Plain text" || first.Options[1].Label != "CSV" ||
		!strings.Contains(first.Context, "Shift+←") || second.Question != "Where should I save the report?" ||
		third.Question != "Who should review it?" {
		t.Fatal("unexpected queued questions", items)
	}
	if alerts, err := s.Inbox.WaitForChange(ctx, "", 0, 0, false); err != nil || len(alerts.Items) != len(items) {
		t.Fatal("expected an alert per question", alerts, err)
	}
	send("\x1b[1;2D") // Shift+Left
	wait(3, first.Question)
	send("2") // Select CSV without depending on the selection cursor's styling.
	if remaining := wait(2, second.Question); remaining[0].ID != second.ID || remaining[1].ID != third.ID {
		t.Fatal("answer removed the wrong question", remaining)
	}
	if q, err := s.Inbox.Get(ctx, first.ID); err != nil || q.Status != "answered" || q.AnswerSource != "session" {
		t.Fatal("missing answer", q, err)
	}
	select {
	case <-replied:
	case <-time.After(5 * time.Second):
		t.Fatal("the model did not receive the selected answer")
	}
	send("\x1d") // Ctrl+] skips locally without a rollout event.
	if remaining := wait(1, third.Question); remaining[0].ID != third.ID {
		t.Fatal("skip removed the wrong question", remaining)
	}
	if q, err := s.Inbox.Get(ctx, second.ID); err != nil || q.Status != "unanswered" || q.Reason != "superseded" || sess.Info().Status != session.StatusRunning {
		t.Fatal("expected a local skip in a live session", q, err)
	}

	send("\x1b") // Close the editor without answering the last question.
	wait(1, " to answer")
	send("\x1b") // Interrupt the turn with Codex still running.
	wait(0, "")
	if q, err := s.Inbox.Get(ctx, third.ID); err != nil || q.Status != "unanswered" || q.Reason != "superseded" || sess.Info().Status != session.StatusRunning {
		t.Fatal("expected a cancelled question in a live session", q, err)
	}
}

// Return one tool call, then keep the turn open. A completion or shutdown
// would itself clear the queue and mask a failure to handle an answer or skip.
func codexQueueProvider(t *testing.T) (string, <-chan struct{}) {
	t.Helper()
	ctx := t.Context()
	var asked atomic.Bool
	replied := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		var req struct {
			Tools []struct{ Name string }
			Input []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode model request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, tool := range req.Tools {
			if tool.Name == "request_user_input_async" && asked.CompareAndSwap(false, true) {
				fmt.Fprint(w, `data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress","output":[]}}

data: {"type":"response.output_item.done","item":{"type":"function_call","id":"fc_1","call_id":"call_ask","name":"request_user_input_async","arguments":"{\"questions\":[{\"title\":\"Which format should I use?\",\"options\":[\"Plain text\",\"CSV\"]},{\"title\":\"Where should I save the report?\"},{\"title\":\"Who should review it?\"}]}","status":"completed"}}

data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[]}}

`)
				return
			}
		}
		for _, item := range req.Input {
			if item.Role == "user" && bytes.Contains(item.Content, []byte("send_user_message_question_reply")) &&
				bytes.Contains(item.Content, []byte("CSV")) {
				select {
				case replied <- struct{}{}:
				default:
				}
			}
		}
		// Codex can accept steering once a response stream has started.
		fmt.Fprint(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_2\",\"status\":\"in_progress\",\"output\":[]}}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, replied
}
