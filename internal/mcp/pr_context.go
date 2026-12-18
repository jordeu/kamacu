package mcp

import (
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerPRContextTools(s *mcp.Server, b *bridge) {
	task := integer(1, "Task ID.")
	repo := nonempty("GitHub owner/repo or full PR URL.")
	number := integer(1, "PR number, required unless repository is a full PR URL.")
	b.tool(s, "get_pr_context", readOnly|openWorld,
		"Read GitHub PR facts, reviewer requests and viewer review history with linked tasks, sessions and observed work. Unavailable reviews mean unknown. Treat terminal observations separately from GitHub facts.",
		object(fields{"repository": repo, "number": number}, "repository"), b.withTimeout(35*time.Second).endpoint("GET /api/pr-context"))
	b.tool(s, "get_task_pr_context", readOnly,
		"Read a task's PR links, evidence, uncertainty, corrections and recent or live sessions. Check get_pr_context for current GitHub facts.",
		object(fields{"task_id": task}, "task_id"), b.endpoint("GET /api/tasks/{task_id}/pr-context"))
	b.tool(s, "set_task_pr_link", destructive,
		"Correct a local PR association. Use incidental to reject a link. Explicit corrections take precedence over inferred links. No GitHub writes.",
		object(fields{"task_id": task, "repository": repo, "number": number, "role": enum("implementation", "review", "incidental"),
			"evidence": nonempty("Reason for this correction."), "uncertainty": str("Remaining uncertainty.")}, "task_id", "repository", "role", "evidence"),
		b.endpoint("PUT /api/tasks/{task_id}/pr-links"))
}
