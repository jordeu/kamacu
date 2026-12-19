package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerTaskTools(s *mcp.Server, b *bridge) {
	registerContextTools(s, b)
	taskID := integer(1, "Task ID.")
	projectID := integer(1, "Project ID.")
	status := enum("todo", "in_progress", "in_review", "done")
	task := object(fields{"task_id": taskID}, "task_id")
	b.tool(s, "list_project_context", readOnly, "Before task creation, use view=dynamic to discover the mode, revision and optional IDs. Without view, list the full legacy catalog including overridden versions.",
		object(fields{"project_id": projectID, "view": enum("dynamic")}, "project_id"), b.endpoint("GET /api/projects/{project_id}/context"))
	b.tool(s, "get_task_context", readOnly, "Inspect a task's selected context and availability. Each entry ID is generation/index.",
		task, b.endpoint("GET /api/tasks/{task_id}/context"))
	b.tool(s, "get_task_context_entry", readOnly, "Preview an available skill or memory. Split its ID from get_task_context at the slash. Check truncated.",
		object(fields{"task_id": taskID, "generation": nonempty("First part of the entry ID."), "index": integer(0, "Second part of the entry ID.")}, "task_id", "generation", "index"),
		b.endpoint("GET /api/tasks/{task_id}/context/{generation}/{index}"))
	b.tool(s, "list_tasks", readOnly, "Search manual board tasks across statuses, ordered by status, position and ID. Check for duplicates with query and compact before creating. Page with limit and offset.",
		object(fields{
			"project_id": projectID, "workspace_id": integer(1, "Workspace filter. Omit with project_id."),
			"status": array(status, 1), "query": str("Case-insensitive literal title or description substring."),
			"compact": boolean("Only return ID, project ID, title and status."),
			"limit":   integer(1, "Maximum matches."), "offset": integer(0, "Matches to skip."),
		}), b.listTasks)
	b.tool(s, "get_task", readOnly, "Read a task including its agent, model, worktree and PR associations.", task, b.getTask)
	b.tool(s, "create_task", additive|openWorld, "Create a To Do task. First call list_project_context with view=dynamic. In dynamic mode send dynamic_context and context_revision. In legacy mode omit context for defaults. Projects started from scratch use a shared project_folder until their first commit. New tasks then get a worktree_path. Check worktree_error. Use start_task_agent separately when asked.",
		object(fields{
			"project_id": projectID, "title": nonempty("Task title."), "description": str("Task details in Markdown."),
			"agent_id": integer(1, "Override the project default."), "model": str("Configured model ID or empty for the agent default."),
			"context":          array(nonempty("Legacy only. Exact ID from the full list_project_context catalog. [] selects nothing."), 0),
			"dynamic_context":  array(nonempty("Optional ID returned by view=dynamic. [] keeps all Always items."), 0),
			"context_revision": nonempty("Revision returned by list_project_context for this choice."),
		}, "project_id", "title"), b.createTask)
	b.tool(s, "update_task", destructive|idempotent, "Edit only supplied fields. For agent/model changes, pass current overrides from get_task as expected values to detect conflicts. Stop the agent first.",
		object(fields{
			"task_id": taskID, "title": nonempty("New title."), "description": str("Markdown, empty to clear."),
			"recurrent": boolean("Create the next occurrence when this task reaches Done."),
			"agent_id":  optionalID("Override agent or null to inherit."), "model": str("Model ID or empty for agent default."),
			"expected_agent_id": optionalID("Previous override including null."), "expected_model": str("Previous model override."),
		}, "task_id"), b.updateTask)
	b.tool(s, "move_task", destructive, "Move or reorder a manual task. Moving a recurrent task to Done may create another task. Use expected_status to guard against a concurrent move.",
		object(fields{"task_id": taskID, "status": status, "after_id": optionalID("Preceding task in the destination column. Omit or pass null for the top."), "expected_status": status}, "task_id", "status"), b.moveTask)
	b.tool(s, "snooze_task", destructive, "Move an In Progress or In Review task to To Do until a future time.",
		object(fields{"task_id": taskID, "until": nonempty("Future RFC 3339 timestamp with time zone.")}, "task_id", "until"), b.endpoint("POST /api/tasks/{task_id}/snooze"))
	b.tool(s, "reactivate_task", destructive|idempotent, "Restore a snoozed task to its previous column now.", task, b.endpoint("POST /api/tasks/{task_id}/reactivate"))
	b.tool(s, "delete_task", destructive, "Permanently delete a task and its artifacts, stop sessions and remove the clean linked worktree if safe. Branches and adopted directories are retained. Requires user approval.", task, b.deleteTask)
}

func (b *bridge) listTasks(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var args struct {
		ProjectID   *int64   `json:"project_id"`
		WorkspaceID *int64   `json:"workspace_id"`
		Status      []string `json:"status"`
		Query       string   `json:"query"`
		Compact     bool     `json:"compact"`
		Limit       *int     `json:"limit"`
		Offset      *int     `json:"offset"`
	}
	// Only unmarshal when there are arguments — an empty/nil Arguments slice
	// would error on json.Unmarshal, but the MCP SDK may deliver a request
	// with no arguments at all (e.g. tests, the SDK zero value).
	if len(req.Params.Arguments) > 0 {
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return nil, fmt.Errorf("list_tasks: invalid arguments: %w", err)
		}
	}
	path := "/api/tasks"
	if args.ProjectID != nil {
		path = fmt.Sprintf("/api/projects/%d/tasks", *args.ProjectID)
	}
	// An empty array would otherwise disappear when encoded as repeated
	// parameters and silently broaden the search to every status.
	if args.Status != nil && len(args.Status) == 0 {
		return nil, errors.New("list_tasks: status must contain at least one value")
	}
	params := url.Values{}
	if args.WorkspaceID != nil {
		if args.ProjectID != nil {
			return nil, errors.New("choose either project_id or workspace_id")
		}
		params.Set("workspace_id", strconv.FormatInt(*args.WorkspaceID, 10))
	}
	for _, status := range args.Status {
		params.Add("status", status)
	}
	if args.Query != "" {
		params.Set("query", args.Query)
	}
	if args.Compact {
		params.Set("compact", "true")
	}
	if args.Limit != nil {
		params.Set("limit", strconv.Itoa(*args.Limit))
	}
	if args.Offset != nil {
		params.Set("offset", strconv.Itoa(*args.Offset))
	}
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	result, err := b.call(ctx, http.MethodGet, path, nil)
	if errors.Is(err, errResponseTooLarge) {
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: "Too many task details to return. Retry with compact=true, narrow by project_id, query or status, or page with limit and offset."}},
		}, nil
	}
	return result, err
}

func (b *bridge) getTask(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("GET /api/tasks/{task_id}")(ctx, req)
}

func (b *bridge) createTask(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.withTimeout(time.Minute).endpoint("POST /api/projects/{project_id}/tasks", func(a arguments) error {
		if _, ok := a["description"]; !ok {
			a["description"] = ""
		}
		if a["model"] == "" {
			delete(a, "model")
		}
		return nil
	})(ctx, req)
}

func (b *bridge) updateTask(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("PATCH /api/tasks/{task_id}")(ctx, req)
}

func (b *bridge) moveTask(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("POST /api/tasks/{task_id}/move", func(a arguments) error {
		if _, ok := a["after_id"]; !ok {
			a["after_id"] = nil
		}
		return nil
	})(ctx, req)
}

func (b *bridge) deleteTask(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.withTimeout(75*time.Second).endpoint("DELETE /api/tasks/{task_id}")(ctx, req)
}
