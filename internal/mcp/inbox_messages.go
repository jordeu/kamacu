package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// These are the user's Inbox actions. The legacy agent feedback tools in
// inbox.go have different semantics and require the launching task's identity.
func registerMessageTools(s *mcp.Server, b *bridge) {
	// Full Markdown and option details can exceed 1 MiB per Inbox page.
	b = b.withLimit(4 << 20)
	id := nonempty("Inbox question ID.")
	revision := integer(1, "Current revision from get_inbox_message.")
	current := object(fields{"question_id": id, "revision": revision}, "question_id", "revision")
	offset := integer(0, "Messages to skip.")
	limit := integer(1, "Maximum messages. Omit for the entire queue.")
	b.tool(s, "list_inbox", readOnly, "List user Inbox messages across tasks, Scratchpad and notifications. Defaults to pending.",
		object(fields{"view": enum("pending", "archived", "snoozed"), "order": enum("oldest", "newest"), "offset": offset}), b.endpoint("GET /api/inbox"))
	b.tool(s, "wait_for_inbox_change", readOnly,
		"Wait for new or changed pending Inbox messages from other sessions. Omit since for current pending items. Pass next_cursor as since on every subsequent call, including after changed=false on timeout. Read get_inbox_message before replying.",
		object(fields{"since": integer(0, "Previous next_cursor, independent of message revisions."), "duration_seconds": bounded(1, maxSubscribeSeconds, "Defaults to 30 seconds.")}),
		b.waitForInboxChange)
	b.tool(s, "get_inbox_message", readOnly, "Read a message, its revision, available options, delivery and action details before responding.",
		object(fields{"question_id": id}, "question_id"), b.endpoint("GET /api/inbox/{question_id}"))
	b.tool(s, "get_inbox_history", readOnly, "Page through earlier messages related to this Inbox item.",
		object(fields{"question_id": id, "offset": offset}, "question_id"), b.endpoint("GET /api/inbox/{question_id}/history"))
	b.tool(s, "get_inbox_catch_up", readOnly, "Read the current Catch up queue in review order. Use limit and offset for large queues.", object(fields{"offset": offset, "limit": limit}), b.endpoint("GET /api/inbox/catch-up"))
	b.tool(s, "list_task_completions", readOnly, "Read pending completion reports for one task. Dismiss each separately only when requested.",
		object(fields{"task_id": integer(0, "Task ID or 0 for Scratchpad."), "offset": offset, "limit": limit}, "task_id"), b.endpoint("GET /api/inbox/tasks/{task_id}/completions"))
	// A standalone client has no Kamacu task session. Give this stdio process
	// its own audit ID. Never accept an identity from tool arguments.
	caller := b.sessionID
	if b.taskID == -1 && caller == "" {
		caller = "mcp:" + uuid.NewString()
	}
	b.tool(s, "answer_inbox_message", destructive|openWorld,
		"Send the user's explicit reply or chosen option. May write to a terminal, execute a saved workflow, move tasks or close sessions. Never decide on the user's behalf. Inspect outcome and delivery before any retry.",
		object(fields{"question_id": id, "revision": revision, "answer": nonempty("Exact user reply, instead of an option."), "option_id": nonempty("One displayed option ID, instead of text.")}, "question_id", "revision"),
		b.withTimeout(time.Minute).endpoint("POST /api/inbox/{question_id}/answer", func(a arguments) error {
			if (a["answer"] == nil) == (a["option_id"] == nil) {
				return errors.New("provide exactly one of answer or option_id")
			}
			if caller == "" || (b.taskID < 0 && b.sessionID != "") {
				return errors.New("provide both KAMACU_TASK_ID and KAMACU_SESSION_ID for a Kamacu agent")
			}
			a["mcp"] = fields{"task_id": b.taskID, "session_id": caller}
			return nil
		}))
	b.tool(s, "dismiss_inbox_message", destructive, "Archive without answering. A dismissal gives no approval. Check outcome for a stale revision.", current, b.endpoint("POST /api/inbox/{question_id}/dismiss"))
	b.tool(s, "requeue_inbox_message", destructive, "Return an eligible archived message to the Inbox when explicitly requested. Check the returned revision.", current, b.endpoint("POST /api/inbox/{question_id}/requeue"))
	b.tool(s, "snooze_inbox_message", destructive|openWorld, "Snooze a pending message, or reactivate with until=null. Check outcome for changes or a pending snooze review.",
		object(fields{"question_id": id, "revision": revision, "until": fields{"type": []string{"string", "null"}, "description": "Future RFC 3339 timestamp with time zone, or null to reactivate."}}, "question_id", "revision", "until"),
		b.endpoint("POST /api/inbox/{question_id}/snooze"))
}

func (b *bridge) waitForInboxChange(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var args struct {
		Since   int64 `json:"since"`
		Seconds int   `json:"duration_seconds"`
	}
	args.Seconds = defaultSubscribeSeconds
	if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
		return nil, err
	}
	data, err := b.inboxChanges(ctx, args.Since, args.Seconds, false)
	if err != nil {
		return nil, err
	}
	return textResult(string(data)), nil
}

func (b *bridge) inboxChanges(ctx context.Context, since int64, seconds int, snapshot bool) ([]byte, error) {
	path := fmt.Sprintf("/api/inbox/pending/changes?duration_seconds=%d&since=%d", seconds, since)
	if snapshot {
		path += "&snapshot=1"
	}
	// Give the server time to return the cursor on a normal wait timeout.
	resp, err := b.withTimeout(time.Duration(seconds+10)*time.Second).do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return b.readBody(resp, path)
}
