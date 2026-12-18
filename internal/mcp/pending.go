package mcp

import (
	"errors"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerPendingTools(s *mcp.Server, b *bridge) {
	filter := object(fields{
		"scope": enum("project", "workspace", "anywhere"), "project_id": integer(1, "Required for project scope."), "workspace_id": integer(1, "Required for workspace scope."),
		"statuses": array(enum("in_review", "in_progress"), 1), "terminal_states": array(enum("closed", "active"), 1),
	}, "scope", "statuses", "terminal_states")
	// The API ignores IDs that aren't used by the selected scope. Reject a
	// mismatch here so an intended project check cannot run across all boards.
	validateScope := func(a arguments) error {
		if (a["scope"] == "project") != (a["project_id"] != nil) || (a["scope"] == "workspace") != (a["workspace_id"] != nil) {
			return errors.New("supply only project_id for project scope, only workspace_id for workspace scope, and neither for anywhere")
		}
		return nil
	}
	queue := b.withTimeout(time.Minute)
	b.tool(s, "preview_pending_check", readOnly, "Count eligible and skipped tasks for a bulk status check without starting agents.", filter, queue.endpoint("POST /api/pending/preview", validateScope))
	b.tool(s, "start_pending_check", destructive|openWorld, "Ask matching agents for a status update, resuming closed sessions where eligible. Preview the same filters and confirm the scope with the user first.", filter, queue.endpoint("POST /api/pending", validateScope))
	b.tool(s, "get_pending_check", readOnly, "Read the current or last bulk status check and per-task outcomes.", object(nil), b.endpoint("GET /api/pending"))
	b.tool(s, "cancel_pending_check", destructive, "Cancel outstanding status checks. Already sent prompts cannot be recalled.",
		object(fields{"id": nonempty("Job ID from get_pending_check.")}, "id"), b.endpoint("POST /api/pending/cancel"))
}
