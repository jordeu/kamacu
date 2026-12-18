package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerWorktreeTools(s *mcp.Server, b *bridge) {
	wt := b.withTimeout(90 * time.Second)
	taskID := integer(1, "Task ID.")
	task := object(fields{"task_id": taskID}, "task_id")
	force := boolean("Discard uncommitted changes. Requires separate, explicit approval.")
	stop := boolean("Stop running sessions before removal. Defaults to false.")
	b.tool(s, "get_task_worktree", readOnly, "Inspect a task's current worktree, changes and running sessions before removal.", task, wt.endpoint("GET /api/tasks/{task_id}/worktree"))
	b.tool(s, "create_task_worktree", additive|idempotent|openWorld, "Provision or retry a task worktree. Check worktree_error in the returned task.", task, wt.endpoint("POST /api/tasks/{task_id}/worktree"))
	b.tool(s, "remove_task_worktree", destructive, "Remove the linked worktree after user approval. By default Kamacu refuses dirty or active worktrees.",
		object(fields{"task_id": taskID, "force": force, "stop_sessions": stop}, "task_id"), wt.endpoint("DELETE /api/tasks/{task_id}/worktree"))

	repo := nonempty("Exact repository path from the worktree list or cleanup preview.")
	path := nonempty("Exact worktree path.")
	owner := integer(0, "Owning task ID, or 0 for an orphan.")
	b.tool(s, "list_worktrees", readOnly|openWorld, "Inspect all projects' worktrees including orphans, stale pointers, changes, PR status and removal blockers.", object(nil), wt.endpoint("GET /api/worktrees"))
	b.tool(s, "remove_worktree", destructive|openWorld, "Remove one worktree identified by list_worktrees. Confirm the path with the user. Check the returned outcome for blockers.",
		object(fields{"repo": repo, "path": path, "task_id": owner, "force": force, "stop_sessions": stop}, "repo", "path", "task_id"),
		wt.endpoint("POST /api/worktrees/remove"))
	b.tool(s, "clear_worktree_pointer", destructive, "Clear a task's stale worktree reference after verifying its directory is missing.", task, wt.endpoint("POST /api/worktrees/clear-pointer"))

	unpushed := boolean("Include worktrees with unpushed commits. Defaults to false.")
	dirty := boolean("Include worktrees with uncommitted changes. Defaults to false.")
	target := object(fields{"repo": repo, "path": path, "task_id": owner, "project_name": str("Project name."), "reason": enum("orphaned", "done", "pr_merged", "pr_closed")}, "repo", "path", "task_id")
	b.tool(s, "preview_worktree_cleanup", readOnly|openWorld, "Dry run. List eligible worktrees for the selected cleanup options without removing anything.",
		object(fields{"include_unpushed": unpushed, "include_dirty": dirty}), wt.endpoint("POST /api/worktrees/clean-eligible?dry_run=1"))
	b.tool(s, "clean_eligible_worktrees", destructive|openWorld, "Remove only user-approved targets from preview_worktree_cleanup using the same options. May permanently discard work. Kamacu rechecks eligibility and counts skipped targets.",
		object(fields{"include_unpushed": unpushed, "include_dirty": dirty, "targets": array(target, 1)}, "targets"), wt.cleanEligible)
}

// Never send a missing selection: the HTTP API interprets it as all eligible
// worktrees. Require the final progress record so a timeout during removal is
// distinguishable from success.
func (b *bridge) cleanEligible(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var selection struct {
		Targets []json.RawMessage `json:"targets"`
	}
	if err := json.Unmarshal(req.Params.Arguments, &selection); err != nil || len(selection.Targets) == 0 {
		return nil, errors.New("select at least one target from preview_worktree_cleanup")
	}
	const path = "/api/worktrees/clean-eligible?stream=1"
	resp, err := b.do(ctx, http.MethodPost, path, bytes.NewReader(req.Params.Arguments))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := b.checkStatus(resp); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 4<<20))
	token, last := req.Params.GetProgressToken(), -1
	for {
		var p struct {
			Total     int  `json:"total"`
			Completed int  `json:"completed"`
			Removed   int  `json:"removed"`
			Skipped   int  `json:"skipped"`
			Done      bool `json:"done"`
		}
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("cleanup interrupted, check list_worktrees before retrying: %w", err)
		}
		if p.Done {
			raw, err := json.Marshal(p)
			return textResult(string(raw)), err
		}
		if token != nil && req.Session != nil && p.Completed > last {
			last = p.Completed
			_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
				ProgressToken: token, Progress: float64(p.Completed), Total: float64(p.Total),
				Message: fmt.Sprintf("%d removed, %d skipped", p.Removed, p.Skipped),
			})
		}
	}
}
