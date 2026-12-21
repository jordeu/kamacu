package mcp

import (
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerSessionImportTools(s *mcp.Server, b *bridge) {
	imports := b.withTimeout(2 * time.Minute)
	b.tool(s, "get_setup_status", readOnly, "Check if initial setup is needed.", object(nil), b.endpoint("GET /api/setup"))
	b.tool(s, "list_recent_sessions", readOnly, "Find recent local agent conversations grouped by Git repository. Includes prompt excerpts. Follow next_offset to page. Already linked sessions are excluded.",
		object(fields{"days": bounded(1, 365, "Lookback in days. Defaults to 7."), "limit": bounded(1, 100, "Sessions per page. Defaults to 50."), "offset": integer(0, "Eligible sessions to skip.")}),
		imports.endpoint("GET /api/session-import", func(a arguments) error {
			if _, ok := a["limit"]; !ok {
				a["limit"] = 50
			}
			return nil
		}))
	engine := enum("claude", "codex", "opencode", "pi", "antigravity")
	session := fields{"engine": engine, "session_id": nonempty("Native conversation ID from list_recent_sessions."),
		"expected_cwd": str("Reviewed checkout directory."), "expected_branch": str("Reviewed branch, empty for detached HEAD.")}
	workspaceID := integer(1, "Workspace for new projects. Omit with workspace_name or task_id.")
	workspaceName := nonempty("Create or reuse a workspace for new projects.")
	taskID := integer(1, "Attach one session to an idle task in the same repository without a saved conversation.")
	b.tool(s, "import_session", destructive, "Import a conversation as a To Do task in the original Git folder, or attach it to an idle task. Does not launch the CLI.",
		object(fields{"engine": engine, "session_id": session["session_id"], "expected_cwd": session["expected_cwd"], "expected_branch": session["expected_branch"],
			"task_id": taskID, "workspace_id": workspaceID, "workspace_name": workspaceName}, "engine", "session_id"),
		imports.endpoint("POST /api/session-import", func(a arguments) error {
			item := arguments{}
			for key := range session {
				if value, ok := a[key]; ok {
					item[key] = value
					delete(a, key)
				}
			}
			a["sessions"] = []arguments{item}
			return nil
		}))
	b.tool(s, "import_sessions", destructive, "Import reviewed conversations together. Pass expected_cwd and expected_branch from the preview to detect changes. To finish setup without importing, send sessions=[] and complete_setup=true.",
		object(fields{"sessions": array(object(session, "engine", "session_id"), 0), "task_id": taskID,
			"workspace_id": workspaceID, "workspace_name": workspaceName, "default_engine": engine, "complete_setup": boolean("Mark initial setup complete.")}, "sessions"),
		imports.endpoint("POST /api/session-import"))
}
