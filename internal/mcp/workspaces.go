package mcp

import (
	"context"
	"net/http"

	"kamacu/internal/quota"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerWorkspaceTools(s *mcp.Server, b *bridge) {
	id := integer(1, "Workspace ID.")
	name := nonempty("Unique workspace name.")
	panels := array(enum(quota.ProviderIDs()...), 0)
	panels["uniqueItems"] = true
	panels["description"] = "Usage panels on project boards and tasks, in display order. Pass [] to hide all panels. New workspaces default to Claude."
	b.tool(s, "list_workspaces", readOnly, "List workspaces, usage panels and agent defaults ordered by name.", object(nil), b.listWorkspaces)
	b.tool(s, "create_workspace", additive, "Create a workspace.", object(fields{"name": name, "usage_panels": panels}, "name"), b.createWorkspace)
	b.tool(s, "update_workspace", destructive|idempotent, "Update only the supplied workspace settings.",
		object(fields{"workspace_id": id, "name": name, "usage_panels": panels, "default_agent_id": optionalID("Agent ID or null for the global default."),
			"notifications_muted": boolean("Ignore pending and incoming GitHub notifications for all projects in this workspace. Project mutes still apply.")}, "workspace_id"), b.updateWorkspace)
	b.tool(s, "delete_workspace", destructive, "Delete an empty, non-default workspace after user approval.",
		object(fields{"workspace_id": id}, "workspace_id"), b.deleteWorkspace)
	b.tool(s, "move_project_to_workspace", destructive|idempotent, "Transfer a project into a workspace.",
		object(fields{"project_id": integer(1, "Project to transfer."), "workspace_id": id}, "project_id", "workspace_id"), b.moveProjectToWorkspace)
}

func (b *bridge) listWorkspaces(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	// list_workspaces takes no args — req.Params.Arguments is ignored. The
	// handler is a one-line delegate to bridge.call.
	return b.call(ctx, http.MethodGet, "/api/workspaces", nil)
}

func (b *bridge) createWorkspace(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("POST /api/workspaces")(ctx, req)
}

func (b *bridge) updateWorkspace(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("PATCH /api/workspaces/{workspace_id}")(ctx, req)
}

func (b *bridge) deleteWorkspace(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("DELETE /api/workspaces/{workspace_id}")(ctx, req)
}

func (b *bridge) moveProjectToWorkspace(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("PATCH /api/projects/{project_id}")(ctx, req)
}
