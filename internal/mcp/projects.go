package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerProjectTools(s *mcp.Server, b *bridge) {
	projectID := integer(1, "Project ID.")
	workspaceID := integer(1, "Workspace ID. Defaults to Personal on creation.")
	project := object(fields{"project_id": projectID}, "project_id")
	b.tool(s, "list_projects", readOnly, "List all Kamacu projects, optionally scoped to a workspace.", object(fields{"workspace_id": workspaceID}), b.listProjects)
	b.tool(s, "get_project", readOnly, "Read the project settings, repository and agent defaults.", project, b.getProject)
	b.tool(s, "get_project_github_origin", readOnly, "Suggest a GitHub repository from the local checkout's origin.", project, b.endpoint("GET /api/projects/{project_id}/github-origin"))
	b.tool(s, "create_project", additive|openWorld, "Supply only a name to start in a new empty folder. Otherwise use repo_path for an existing Git checkout or repo for a managed GitHub clone. Returns the absolute repo_path.",
		object(fields{"name": str("Required to start from scratch. Defaults to the folder or repository name for imports."), "repo_path": str("Absolute Git checkout path on the server."), "repo": str("GitHub owner/name or repository URL."),
			"workspace_id": workspaceID, "agent_id": optionalID("Pin this agent, pass null to inherit from the workspace, or omit to pin the global default.")}), b.createProject)
	b.tool(s, "update_project", destructive|openWorld, "Update only supplied project settings. Use move_project_to_workspace to transfer a project.",
		object(fields{"project_id": projectID, "name": nonempty("Display name."), "description": str("Up to 280 characters."),
			"github_repo": str("GitHub owner/name or empty to unlink."), "icon_letters": str("Up to two initials."), "icon_color": str("Palette color."),
			"agent_id": optionalID("Pin an agent or pass null to inherit the workspace default."), "pinned": boolean("Pin or unpin the project."),
			"notifications_muted": boolean("Ignore pending and incoming GitHub notifications for this project's repository. Workspace mutes still apply.")}, "project_id"), b.updateProject)
	b.tool(s, "delete_project", destructive, "Permanently delete a project, its tasks and artifacts. Folder projects keep their directory. Managed checkouts are removed after safety checks. Inspect conflict reasons before considering force. Requires user approval.",
		object(fields{"project_id": projectID, "force": boolean("Only with explicit consent to stop sessions and discard local changes, commits, stashes and locked task worktrees.")}, "project_id"), b.deleteProject)
}

func (b *bridge) listProjects(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("GET /api/projects")(ctx, req)
}

func (b *bridge) getProject(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("GET /api/projects/{project_id}")(ctx, req)
}

func (b *bridge) createProject(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var args struct {
		Name        string          `json:"name"`
		AgentID     json.RawMessage `json:"agent_id"`
		RepoPath    string          `json:"repo_path"`
		Repo        string          `json:"repo"`
		WorkspaceID *int64          `json:"workspace_id"`
	}
	if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
		return nil, fmt.Errorf("create_project: invalid arguments: %w", err)
	}
	repo, folder := strings.TrimSpace(args.Repo), strings.TrimSpace(args.RepoPath)
	if repo != "" && folder != "" {
		return nil, fmt.Errorf("choose either repo or repo_path")
	}
	if repo == "" && folder == "" && strings.TrimSpace(args.Name) == "" {
		return nil, fmt.Errorf("provide a name to start from scratch, or specify repo or repo_path")
	}
	body := map[string]any{
		"name":      args.Name,
		"repo_path": args.RepoPath,
		"repo":      args.Repo,
	}
	if args.WorkspaceID != nil {
		body["workspace_id"] = *args.WorkspaceID
	}
	if args.AgentID != nil {
		body["agent_id"] = args.AgentID
	}
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("create_project: marshal body: %w", err)
	}
	return b.withTimeout(2*time.Minute).call(ctx, http.MethodPost, "/api/projects", bytes.NewReader(jsonBody))
}

func (b *bridge) updateProject(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.endpoint("PATCH /api/projects/{project_id}", func(a arguments) error {
		// Project transfers are a separate operation.
		delete(a, "workspace_id")
		return nil
	})(ctx, req)
}

func (b *bridge) deleteProject(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return b.withTimeout(2*time.Minute).endpoint("DELETE /api/projects/{project_id}", func(a arguments) error {
		if a["force"] == false {
			delete(a, "force")
		}
		return nil
	})(ctx, req)
}
