package mcp

import (
	"errors"
	"time"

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
	b.tool(s, "get_inbox_message", readOnly, "Read a message, its revision, available options, delivery and action details before responding.",
		object(fields{"question_id": id}, "question_id"), b.endpoint("GET /api/inbox/{question_id}"))
	b.tool(s, "get_inbox_history", readOnly, "Page through earlier messages related to this Inbox item.",
		object(fields{"question_id": id, "offset": offset}, "question_id"), b.endpoint("GET /api/inbox/{question_id}/history"))
	b.tool(s, "get_inbox_catch_up", readOnly, "Read the current Catch up queue in review order. Use limit and offset for large queues.", object(fields{"offset": offset, "limit": limit}), b.endpoint("GET /api/inbox/catch-up"))
	b.tool(s, "list_task_completions", readOnly, "Read pending completion reports for one task. Dismiss each separately only when requested.",
		object(fields{"task_id": integer(0, "Task ID or 0 for Scratchpad."), "offset": offset, "limit": limit}, "task_id"), b.endpoint("GET /api/inbox/tasks/{task_id}/completions"))
	b.tool(s, "answer_inbox_message", destructive|openWorld,
		"Send the user's explicit reply or chosen option. May write to a terminal, execute a saved workflow, move tasks or close sessions. Never decide on the user's behalf. Inspect outcome and delivery before any retry.",
		object(fields{"question_id": id, "revision": revision, "answer": nonempty("Exact user reply, instead of an option."), "option_id": nonempty("One displayed option ID, instead of text.")}, "question_id", "revision"),
		b.withTimeout(time.Minute).endpoint("POST /api/inbox/{question_id}/answer", func(a arguments) error {
			if (a["answer"] == nil) == (a["option_id"] == nil) {
				return errors.New("provide exactly one of answer or option_id")
			}
			return nil
		}))
	b.tool(s, "dismiss_inbox_message", destructive, "Archive without answering. A dismissal gives no approval. Check outcome for a stale revision.", current, b.endpoint("POST /api/inbox/{question_id}/dismiss"))
	b.tool(s, "requeue_inbox_message", destructive, "Return an eligible archived message to the Inbox when explicitly requested. Check the returned revision.", current, b.endpoint("POST /api/inbox/{question_id}/requeue"))
	b.tool(s, "snooze_inbox_message", destructive|openWorld, "Snooze a pending message, or reactivate with until=null. Check outcome for changes or a pending snooze review.",
		object(fields{"question_id": id, "revision": revision, "until": fields{"type": []string{"string", "null"}, "description": "Future RFC 3339 timestamp with time zone, or null to reactivate."}}, "question_id", "revision", "until"),
		b.endpoint("POST /api/inbox/{question_id}/snooze"))
}
