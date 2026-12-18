package mcp

import (
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerDiffTools(s *mcp.Server, b *bridge) {
	review := b.withTimeout(90 * time.Second).withLimit(25 << 20)
	taskID := integer(1, "Task ID.")
	path := nonempty("Relative path from get_task_diff.")
	version := nonempty("File reviewHash from get_task_diff.")
	base := nonempty("Resolved base from get_task_diff.")
	mergeBase := nonempty("mergeBase from the same comparison.")
	comparison := func(a arguments) error {
		a["mergeBase"] = a["merge_base"]
		delete(a, "merge_base")
		return nil
	}
	b.tool(s, "get_task_diff", readOnly|openWorld, "Review task changes, per-file hashes, viewed flags and previous feedback. For large changes, start with summary=true then request individual paths. Totals cover the whole comparison.",
		object(fields{
			"task_id": taskID, "summary": boolean("Omit hunk contents."), "path": path,
			"offset": integer(0, "Files to skip."), "limit": integer(1, "Maximum files to return."),
		}, "task_id"), review.endpoint("GET /api/tasks/{task_id}/diff"))
	b.tool(s, "get_diff_content", readOnly|openWorld, "Read oldText and newText for one changed file, up to 2 MiB per side. Refresh get_task_diff on a version conflict.",
		object(fields{"task_id": taskID, "path": path, "version": version, "base": base, "merge_base": mergeBase}, "task_id", "path", "version", "base", "merge_base"),
		review.endpoint("GET /api/tasks/{task_id}/diff/content", comparison))
	b.tool(s, "set_diff_viewed", destructive|idempotent, "Mark this version of a file viewed or unviewed. Use the rendered hash, distinct from reviewHash.",
		object(fields{"task_id": taskID, "path": path, "hash": nonempty("File hash from get_task_diff."), "viewed": boolean("Desired viewed state.")}, "task_id", "path", "hash", "viewed"),
		b.endpoint("PUT /api/tasks/{task_id}/diff/viewed"))
	note := object(fields{
		"path": path, "version": version, "side": enum("file", "old", "new"),
		"start": integer(0, "First line, 1-based. Omit for file notes."), "end": integer(0, "Last line inclusive. Omit for file notes."),
		"quote": str("Selected lines. Omit for file notes."), "intent": enum("question", "change"), "text": nonempty("Review note."),
	}, "path", "version", "side", "intent", "text")
	b.tool(s, "send_diff_feedback", destructive|openWorld, "Submit the exact user-approved prompt once to the idle task agent and save its review notes. Refresh on a comparison conflict. Check delivery before any retry.",
		object(fields{
			"task_id": taskID, "session_id": nonempty("Idle agent session for this task."), "base": base, "merge_base": mergeBase,
			"message": nonempty("Full prompt including notes, up to 128 KiB."), "notes": array(note, 1),
		}, "task_id", "session_id", "base", "merge_base", "message", "notes"),
		review.endpoint("POST /api/tasks/{task_id}/diff/feedback", comparison, func(a arguments) error {
			a["sessionId"] = a["session_id"]
			delete(a, "session_id")
			return nil
		}))
}
