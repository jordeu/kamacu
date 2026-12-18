package mcp

import (
	"context"
	"encoding/json"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerReviewTools(s *mcp.Server, b *bridge) {
	gh := b.withLimit(4 << 20).withTimeout(45 * time.Second)
	projectID := integer(1, "Project ID.")
	number := integer(1, "Pull request number.")
	review := object(fields{"project_id": projectID, "pr_number": number}, "project_id", "pr_number")
	b.tool(s, "get_github_status", readOnly|openWorld, "Check GitHub CLI availability and optionally authentication.",
		object(fields{"check": boolean("Check authentication as well as availability.")}), gh.endpoint("GET /api/github/status"))
	b.tool(s, "list_issues", readOnly|openWorld, "Search GitHub issues in a linked project. Already imported issues include task_id. Increment page while has_more.",
		object(fields{"project_id": projectID, "q": str("Search text, up to 256 bytes."), "page": bounded(1, 33, "Page number, default 1."),
			"include_closed": boolean("Include closed issues."), "assigned_to_me": boolean("Only issues assigned to the signed-in user.")}, "project_id"),
		gh.endpoint("GET /api/projects/{project_id}/issues"))
	issue := object(fields{"project_id": projectID, "issue_number": integer(1, "Issue number.")}, "project_id", "issue_number")
	b.tool(s, "get_issue", readOnly|openWorld, "Read a GitHub issue from a linked project.", issue, gh.endpoint("GET /api/projects/{project_id}/issues/{issue_number}"))
	b.tool(s, "import_issue", additive|idempotent|openWorld, "Import a GitHub issue into To Do and provision the worktree. Returns the existing task on repeat.",
		issue, b.withTimeout(time.Minute).endpoint("POST /api/projects/{project_id}/issues/{issue_number}/import"))
	queue := fields{"project_id": projectID, "refresh": boolean("Refresh from GitHub."), "include_hidden": boolean("Include locally hidden reviews.")}
	b.tool(s, "list_pending_reviews", readOnly|openWorld, "List PRs awaiting the signed-in user's review.", object(queue, "project_id"), b.listPendingReviews)
	b.tool(s, "list_recently_reviewed", readOnly|openWorld, "List PRs the signed-in user has reviewed.", object(queue, "project_id"), b.listRecentlyReviewed)
	b.tool(s, "list_pull_requests", readOnly|openWorld, "Read both project review queues with cache state, or set scope=open for all open PRs.",
		object(fields{"project_id": projectID, "refresh": queue["refresh"], "include_hidden": queue["include_hidden"], "scope": enum("open")}, "project_id"), b.listPullRequests)
	b.tool(s, "get_pull_request", readOnly|openWorld, "Read the current PR description, author, branches and commits without creating a review task.", review,
		gh.endpoint("GET /api/projects/{project_id}/pull-requests/{pr_number}"))
	b.tool(s, "set_pr_visibility", destructive|idempotent, "Hide or restore a PR in the project's review queues. This changes only Kamacu.",
		object(fields{"project_id": projectID, "pr_number": number, "hidden": boolean("True to hide, false to restore.")}, "project_id", "pr_number", "hidden"),
		b.endpoint("PUT /api/projects/{project_id}/pull-requests/{pr_number}/visibility"))
	b.tool(s, "get_pr_status", readOnly|openWorld, "Read the project's PR status snapshot, including checks and reviews.", review,
		gh.endpoint("GET /api/projects/{project_id}/pull-requests/{pr_number}/status"))
	b.tool(s, "list_task_pr_statuses", readOnly|openWorld, "Read statuses of PRs linked to manual project tasks.",
		object(fields{"project_id": projectID, "active": boolean("Only In Progress and In Review tasks."), "refresh": queue["refresh"]}, "project_id"),
		gh.endpoint("GET /api/projects/{project_id}/task-pr-statuses"))
	b.tool(s, "refresh_task_pr_status", readOnly|openWorld, "Refresh one PR linked to a project, including explicit cross-repository task links.",
		object(fields{"project_id": projectID, "repository": nonempty("GitHub owner/repo."), "number": number}, "project_id", "repository", "number"),
		gh.endpoint("POST /api/projects/{project_id}/task-pr-statuses/refresh"))
	b.tool(s, "open_review", additive|openWorld, "Create or reopen a review task with a worktree at the PR head. Returns task and PR details. Start the agent separately.", review, b.openReview)
	inline := object(fields{"path": nonempty("Changed file path."), "line": integer(1, "Line number."), "body": nonempty("Comment text.")}, "path", "line", "body")
	b.tool(s, "post_pr_review", destructive|openWorld, "Publish a GitHub review and notify the author. Obtain explicit user approval for the exact review before sending.",
		object(fields{"project_id": projectID, "pr_number": number, "verdict": enum("approve", "request_changes", "comment"), "body": str("Overall review text."), "inline_comments": array(inline, 0)}, "project_id", "pr_number", "verdict"), b.postPRReview)
	b.tool(s, "get_activity", readOnly|openWorld, "View completed tasks, reviews and duration statistics across a project, workspace or all projects.",
		object(fields{"scope": fields{"type": "string", "pattern": "^(global|(workspace|project):[0-9]+)$", "description": "global, workspace:ID or project:ID."}, "window": enum("week", "month")}),
		gh.endpoint("GET /api/activity"))
}

func (b *bridge) listPullRequests(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.listReviews(ctx, req, "")
}

func (b *bridge) listPendingReviews(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.listReviews(ctx, req, "prs")
}

func (b *bridge) listRecentlyReviewed(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.listReviews(ctx, req, "reviewed")
}

// A stale queue can have rows even when the lookup failed. Preserve the full
// result on degraded state, including evidence of staleness.
func (b *bridge) listReviews(ctx context.Context, req *mcp.CallToolRequest, queue string) (*mcp.CallToolResult, error) {
	result, err := b.withLimit(4<<20).withTimeout(45*time.Second).endpoint("GET /api/projects/{project_id}/pull-requests")(ctx, req)
	if err != nil {
		return nil, err
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result.Content[0].(*mcp.TextContent).Text), &data); err != nil {
		return nil, err
	}
	if string(data["state"]) != `"ok"` {
		result.IsError = true
		return result, nil
	}
	if queue == "" {
		return result, nil
	}
	raw := data[queue]
	if len(raw) == 0 || string(raw) == "null" {
		return textResult("[]"), nil
	}
	return textResult(string(raw)), nil
}

func (b *bridge) openReview(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.withTimeout(time.Minute).endpoint("POST /api/projects/{project_id}/pull-requests/{pr_number}/review")(ctx, req)
}

func (b *bridge) postPRReview(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.withTimeout(45*time.Second).endpoint("POST /api/projects/{project_id}/pull-requests/{pr_number}/reviews")(ctx, req)
}
