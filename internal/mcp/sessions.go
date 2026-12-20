package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const subscribeTailCap = 1 << 20

const (
	defaultSubscribeSeconds = 30
	maxSubscribeSeconds     = 300
)

func registerSessionTools(s *mcp.Server, b *bridge) {
	id := nonempty("Live session ID from list_sessions.")
	session := object(fields{"session_id": id}, "session_id")
	taskID := integer(1, "Task ID.")
	scope := enum("global")
	resume := boolean("Resume a saved conversation instead of starting fresh.")
	encoding := enum("base64", "utf-8")
	b.tool(s, "list_sessions", readOnly, "List agent and shell sessions. Choose at most one filter. Use scope=global for Scratchpad or scope=assistant for the Kamacu assistant. Include orphaned tmux tabs with a task or Scratchpad filter to reattach them.",
		object(fields{"project_id": integer(1, "Project ID."), "task_id": taskID, "scope": enum("global", "assistant"), "include_orphaned": boolean("Include surviving tmux tabs with a tmuxName and no live ID.")}), b.listSessions)
	b.tool(s, "wait_for_session_change", readOnly, "Wait for the next Kamacu session change, then refresh list_sessions and agent statuses. Returns changed=false on timeout. Use subscribe_session_output for terminal text.",
		object(fields{"duration_seconds": bounded(1, 300, "Defaults to 30 seconds.")}), b.waitForSessionChange)
	b.tool(s, "get_session", readOnly, "Inspect session status, agent, task, exit information and observed work.", session, b.getSession)
	b.tool(s, "get_session_output", readOnly, "Read recent terminal output. Use encoding=utf-8 for readable text, or the default base64 to preserve exact bytes.",
		object(fields{"session_id": id, "bytes": integer(1, "Last N bytes. Defaults to 4096, capped at 524288."), "encoding": encoding}, "session_id"), b.getSessionOutput)
	b.tool(s, "subscribe_session_output", readOnly, "Collect terminal output for up to 300 seconds. Returns the latest MiB, truncation and exit state. Default encoding is base64.",
		object(fields{"session_id": id, "duration_seconds": bounded(1, 300, "Defaults to 30 seconds."), "include_history": boolean("Replay the current buffer before live output."), "encoding": encoding}, "session_id"), b.subscribeSessionOutput)
	b.tool(s, "start_task_agent", destructive|openWorld, "Start an agent in the task worktree or shared project folder only when asked. With send_description, inspect prompt_delivery (delivered, not_ready or uncertain). Never resend on an ambiguous result.",
		object(fields{"task_id": taskID, "resume": resume, "send_description": boolean("For a fresh start, wait for an empty prompt and submit the nonblank task description once.")}, "task_id"), b.startTaskAgent)
	b.tool(s, "start_global_agent", destructive|openWorld, "Start or resume the Scratchpad agent when requested.", object(fields{"resume": resume}),
		b.endpoint("POST /api/sessions", func(a arguments) error { a["scope"], a["kind"] = "global", "agent"; return nil }))
	b.tool(s, "start_shell", additive|openWorld, "Open a shell in a task (task_id), Scratchpad (scope=global), or an unscoped terminal (omit both). To reattach, include its tmuxName and the original scope.",
		object(fields{"task_id": taskID, "scope": scope, "reattach_tmux_name": nonempty("Orphaned tmuxName returned by list_sessions.")}), b.endpoint("POST /api/sessions", func(a arguments) error {
			if a["task_id"] != nil && a["scope"] != nil {
				return errors.New("choose either task_id or scope")
			}
			if a["reattach_tmux_name"] != nil && a["scope"] == nil && a["task_id"] == nil {
				return errors.New("reattachment requires the original task_id or scope")
			}
			return nil
		}))
	b.tool(s, "rename_session", destructive|idempotent, "Rename a terminal tab.", object(fields{"session_id": id, "label": str("New label. Empty resets a tmux tab.")}, "session_id", "label"), b.endpoint("PATCH /api/sessions/{session_id}"))
	b.tool(s, "stop_session", destructive|idempotent, "Request termination of a running terminal and its processes. Check get_session for exit before deleting.", session, b.endpoint("POST /api/sessions/{session_id}/stop"))
	b.tool(s, "delete_session", destructive, "Remove an exited terminal and its replay buffer. Running sessions must be stopped first.", session, b.endpoint("DELETE /api/sessions/{session_id}"))
	b.tool(s, "send_session_message", destructive|openWorld, "Paste a message and press Enter in a terminal. Can execute commands. Verify the target and obtain approval before sending.",
		object(fields{"session_id": id, "message": str("Message to paste and submit.")}, "session_id", "message"), b.sendSessionMessage)
	b.tool(s, "send_session_keys", destructive|openWorld, "Send exact terminal keystrokes, including control characters, with no added Enter. Can execute commands or interrupt work. Verify the target and obtain approval first.",
		object(fields{"session_id": id, "keys": nonempty("UTF-8 terminal input, e.g. a carriage return for Enter.")}, "session_id", "keys"), b.endpoint("POST /api/sessions/{session_id}/keys"))
	b.tool(s, "resize_session", destructive, "Resize the shared terminal. Attached browsers may resize it again.",
		object(fields{"session_id": id, "cols": bounded(1, 1000, "Columns."), "rows": bounded(1, 1000, "Rows."),
			"force_redraw": boolean("Request a repaint even at the current size. Use once on reconnect.")}, "session_id", "cols", "rows"), b.endpoint("POST /api/sessions/{session_id}/resize"))
}

func emptySubscribeEnvelope() *mcp.CallToolResult {
	return textResult(`{"encoding":"base64","output":"","bytes":0,"truncated":false,"exited":false}`)
}

type subscribeEnvelope struct {
	Encoding      string `json:"encoding"`
	Output        string `json:"output"`
	Bytes         int    `json:"bytes"`                   // raw byte count of the tail
	Truncated     bool   `json:"truncated"`               // D-04: tail cap (1 MiB) was hit
	Exited        bool   `json:"exited"`                  // D-03: session exited mid-tail
	ExitCode      *int   `json:"exitCode,omitempty"`      // D-03: present iff exited
	StopRequested bool   `json:"stopRequested,omitempty"` // D-03: present iff server-requested stop
}

func (b *bridge) subscribeSessionOutput(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var args struct {
		SessionID       string `json:"session_id"`
		DurationSeconds *int   `json:"duration_seconds"`
		IncludeHistory  *bool  `json:"include_history"`
		Encoding        string `json:"encoding"`
	}
	if len(req.Params.Arguments) > 0 {
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return nil, fmt.Errorf("subscribe_session_output: invalid arguments: %w", err)
		}
	}
	if !validSegment(args.SessionID) {
		return nil, errors.New("subscribe_session_output: session_id is required")
	}
	// Clamp duration: default 30s; floor 1s; ceiling maxSubscribeSeconds (300).
	effective := defaultSubscribeSeconds
	if args.DurationSeconds != nil {
		effective = *args.DurationSeconds
	}
	if effective < 1 {
		effective = 1
	}
	if effective > maxSubscribeSeconds {
		effective = maxSubscribeSeconds
	}
	includeHistory := args.IncludeHistory != nil && *args.IncludeHistory

	path := "/api/sessions/" + url.PathEscape(args.SessionID) + fmt.Sprintf("/subscribe?duration_seconds=%d&include_history=%v", effective, includeHistory)
	// Give the server time to finish even at the 300-second maximum.
	resp, err := b.withTimeout(time.Duration(effective+10)*time.Second).do(ctx, http.MethodGet, path, nil)
	if err != nil {
		// No bytes arrived before cancellation.
		if errors.Is(err, context.Canceled) {
			return emptySubscribeEnvelope(), nil
		}
		return nil, fmt.Errorf("kamacu subscribe: %w", err)
	}
	defer resp.Body.Close()
	if err := b.checkStatus(resp); err != nil {
		return nil, err
	}

	// Keep only the newest bytes of a long stream.
	buf := make([]byte, 0, subscribeTailCap)
	truncated := false
	chunk := make([]byte, 8192)
	for {
		n, readErr := resp.Body.Read(chunk)
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			if len(buf) > subscribeTailCap {
				buf = buf[len(buf)-subscribeTailCap:]
				truncated = true
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) && !errors.Is(readErr, context.Canceled) {
				return nil, fmt.Errorf("session output stream interrupted: %w", readErr)
			}
			break
		}
	}

	// Read exit metadata separately because the stream is raw PTY data.
	exited := false
	var exitCode *int
	stopRequested := false
	if info, infoErr := b.do(ctx, http.MethodGet, "/api/sessions/"+url.PathEscape(args.SessionID), nil); infoErr == nil {
		defer info.Body.Close()
		if info.StatusCode == http.StatusOK {
			infoBody, _ := io.ReadAll(io.LimitReader(info.Body, maxBodyBytes))
			var infoStruct struct {
				Status        string `json:"status"`
				ExitCode      *int   `json:"exitCode"`
				StopRequested bool   `json:"stopRequested"`
			}
			if json.Unmarshal(infoBody, &infoStruct) == nil {
				exited = infoStruct.Status == "exited"
				exitCode = infoStruct.ExitCode
				stopRequested = infoStruct.StopRequested
			}
		}
	}
	// Keep the collected output even if the session has already been removed.
	envelope := subscribeEnvelope{
		Encoding:      args.Encoding,
		Bytes:         len(buf),
		Truncated:     truncated,
		Exited:        exited,
		ExitCode:      exitCode,
		StopRequested: stopRequested,
	}
	if args.Encoding == "utf-8" {
		envelope.Output = string(buf)
	} else {
		envelope.Encoding, envelope.Output = "base64", base64.StdEncoding.EncodeToString(buf)
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		// Marshal of a fixed struct should never fail; surface as an error so
		// the agent CLI sees something rather than a silent nil.
		return nil, fmt.Errorf("kamacu subscribe: marshal envelope: %w", err)
	}
	return textResult(string(body)), nil
}

func (b *bridge) listSessions(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var args struct {
		ProjectID       *int64 `json:"project_id"`
		TaskID          *int64 `json:"task_id"`
		Scope           string `json:"scope"`
		IncludeOrphaned bool   `json:"include_orphaned"`
	}
	if len(req.Params.Arguments) > 0 {
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return nil, fmt.Errorf("list_sessions: invalid arguments: %w", err)
		}
	}
	if (args.Scope != "" && (args.TaskID != nil || args.ProjectID != nil)) || (args.ProjectID != nil && args.TaskID != nil) {
		return nil, errors.New("use only one of project_id, task_id or scope")
	}
	query := ""
	if args.Scope == "global" || args.Scope == "assistant" {
		query = "?scope=" + args.Scope
	} else if args.ProjectID != nil {
		query = fmt.Sprintf("?project_id=%d", *args.ProjectID)
	} else if args.TaskID != nil {
		query = fmt.Sprintf("?task_id=%d", *args.TaskID)
	}
	res, err := b.call(ctx, http.MethodGet, "/api/sessions"+query, nil)
	if err != nil {
		return nil, err
	}

	// Preserve the default list of operable IDs for existing clients.
	if args.IncludeOrphaned {
		return res, nil
	}
	tc := res.Content[0].(*mcp.TextContent)
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(tc.Text), &rows); err != nil {
		// Not a JSON array — degrade to passthrough (e.g. an error body).
		return res, nil
	}
	filtered := make([]map[string]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		if string(row["orphaned"]) == "true" {
			continue
		}
		filtered = append(filtered, row)
	}
	out, err := json.Marshal(filtered)
	if err != nil {
		// Marshal should never fail for decoded JSON, but degrade safely.
		return res, nil
	}
	return textResult(string(out)), nil
}

func (b *bridge) getSession(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("GET /api/sessions/{session_id}")(ctx, req)
}

func (b *bridge) getSessionOutput(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var args struct {
		SessionID string `json:"session_id"`
		Bytes     *int   `json:"bytes"`
		Encoding  string `json:"encoding"`
	}
	if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
		return nil, fmt.Errorf("get_session_output: invalid arguments: %w", err)
	}
	if !validSegment(args.SessionID) {
		return nil, errors.New("invalid session_id")
	}
	escaped := url.PathEscape(args.SessionID)
	path := "/api/sessions/" + escaped + "/output"
	if args.Bytes != nil {
		path += "?bytes=" + strconv.Itoa(*args.Bytes)
	}
	res, err := b.call(ctx, http.MethodGet, path, nil)
	if err != nil || args.Encoding != "utf-8" {
		return res, err
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &data); err != nil {
		return nil, err
	}
	out, ok := data["output"].(string)
	if !ok || data["encoding"] != "base64" {
		return nil, errors.New("invalid session output")
	}
	raw, err := base64.StdEncoding.DecodeString(out)
	if err != nil {
		return nil, err
	}
	data["encoding"], data["output"] = "utf-8", string(raw)
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return textResult(string(encoded)), nil
}

func (b *bridge) startTaskAgent(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var args struct {
		TaskID          int64 `json:"task_id"`
		SendDescription bool  `json:"send_description"`
		Resume          bool  `json:"resume"`
	}
	if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
		return nil, fmt.Errorf("start_task_agent: invalid arguments: %w", err)
	}
	if args.Resume && args.SendDescription {
		return nil, errors.New("send_description requires a fresh task agent")
	}
	payload := map[string]any{"kind": "agent", "task_id": args.TaskID, "resume": args.Resume}
	if args.SendDescription {
		payload["send_description"] = true
		// Allow for launch, 30s readiness and 10s confirmation without
		// changing the shared client's timeout for unrelated calls.
		b = b.withTimeout(time.Minute)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("start_task_agent: marshal body: %w", err)
	}
	return b.call(ctx, http.MethodPost, "/api/sessions", bytes.NewReader(body))
}

func (b *bridge) sendSessionMessage(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("POST /api/sessions/{session_id}/input")(ctx, req)
}

// The event stream sends an initial invalidation on every connection. Only
// a subsequent "changed" event indicates a transition during this wait.
func (b *bridge) waitForSessionChange(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var a struct {
		Seconds int `json:"duration_seconds"`
	}
	a.Seconds = defaultSubscribeSeconds
	if err := json.Unmarshal(req.Params.Arguments, &a); err != nil {
		return nil, err
	}
	wait := time.Duration(a.Seconds) * time.Second
	stream, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	resp, err := b.withTimeout(wait+time.Second).do(stream, http.MethodGet, "/api/sessions/events", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := b.checkStatus(resp); err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(resp.Body)
	connected := false
	for scanner.Scan() {
		if scanner.Text() != "data: changed" {
			continue
		}
		if connected {
			return textResult(`{"changed":true}`), nil
		}
		connected = true
	}
	if connected && stream.Err() == context.DeadlineExceeded && ctx.Err() == nil {
		return textResult(`{"changed":false}`), nil
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("session event stream ended early, refresh list_sessions")
}
