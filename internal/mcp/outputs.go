package mcp

// Describe the stable parts of Kamacu responses. The HTTP API is additive:
// allow newer server versions to supply more fields. Array responses have
// an items envelope so clients using older MCP revisions also get objects.
func outputSchema(name string) fields {
	text := fields{"type": "string"}
	number := fields{"type": "integer"}
	flag := fields{"type": "boolean"}
	record := fields{"type": "object"}
	nullableText := fields{"type": []string{"string", "null"}}
	nullableID := fields{"type": []string{"integer", "null"}}
	records := fields{"type": []string{"array", "null"}, "items": record}
	shape := func(properties fields, required ...string) fields {
		s := fields{"type": "object", "properties": properties}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	list := func(item fields) fields {
		return shape(fields{"items": array(item, 0)}, "items")
	}
	task := shape(fields{"id": number, "project_id": number, "title": text, "status": text, "agent_id": nullableID, "model": text, "project_folder": nullableText, "worktree_path": nullableText, "worktree_error": nullableText, "context_summary": record, "context_error": text})
	project := shape(fields{"id": number, "name": text, "workspace_id": number, "agent_id": nullableID, "repo_path": text, "from_scratch": flag, "managed": flag, "pinned": flag})
	workspace := shape(fields{"id": number, "name": text, "default_agent_id": nullableID, "usage_panels": array(text, 0)})
	session := shape(fields{
		"id": text, "status": text, "kind": text, "label": text, "engine": text, "taskId": number,
		"global": flag, "assistant": flag, "assistantId": text, "orphaned": flag, "prompt_delivery": text,
	})
	artifact := shape(fields{"id": text, "task_id": number, "title": text, "revision": text})
	share := shape(fields{"id": text, "task_id": number, "artifact_id": text, "title": text, "revision": text, "created_at": text, "service_url": text, "confirmed": flag,
		"auto_update": flag, "updating": flag, "sync_error": text, "version": text, "source_revision": text})
	message := shape(fields{"id": text, "task_id": number, "revision": number, "status": text, "summary": text, "options": records, "answer": text, "answer_source": text, "answer_session_id": text})
	control := shape(fields{
		"ref": text, "role": text, "label": text, "disabled": flag, "state": text, "options": array(text, 0),
	}, "ref", "role", "label")
	frontend := shape(fields{
		"client_id": text, "name": text, "mode": text, "view": text, "route": text,
		"workspace_id": number, "project_id": number, "task_id": number, "session_id": text,
		"message_id": text, "artifact_id": text, "revision": text, "tab": text, "section": text,
		"visible": flag, "focused": flag, "audio": text, "fullscreen": flag, "catch_up": flag,
		"assistant_open": flag, "dialog_open": flag, "controls": array(control, 0), "next_offset": number,
	}, "client_id", "name", "route")
	ruleSet := shape(fields{"id": text, "revision": number, "rules": records})
	switch name {
	case "get_health":
		return shape(fields{"status": text, "version": text}, "status", "version")
	case "list_tasks":
		return list(task)
	case "get_task", "create_task", "update_task", "move_task", "snooze_task", "reactivate_task", "create_task_worktree":
		return task
	case "list_projects":
		return list(project)
	case "get_project", "create_project", "update_project", "move_project_to_workspace":
		return project
	case "get_project_github_origin":
		return shape(fields{"suggestion": text})
	case "list_workspaces":
		return list(workspace)
	case "create_workspace", "update_workspace":
		return workspace
	case "list_project_context":
		return shape(fields{"items": array(record, 0), "mode": text, "revision": text, "always_skills": number, "always_memories": number, "unavailable": array(text, 0)}, "items")
	case "list_context_sources":
		return shape(fields{"items": array(record, 0), "revision": text, "total": number, "next_cursor": text, "policy_problems": records}, "items", "revision", "total")
	case "get_skill_source":
		return shape(fields{"source_id": text, "variant": text, "content_revision": text, "text": text, "truncated": flag, "next_cursor": text}, "text", "truncated", "content_revision", "source_id")
	case "get_context_policy":
		return shape(fields{"scope": text, "owner_id": number, "name": text, "mode": text, "local": record, "entries": records, "revision": text, "missing": records, "coverage": records}, "revision", "entries", "scope")
	case "preview_context_policy", "update_context_policy":
		return shape(fields{"preview_id": text, "expires_at": number, "policy": record, "affected": records, "unchanged_siblings": records, "unchanged": number}, "policy", "affected")
	case "set_recurring_task_context":
		return shape(fields{"task_id": number, "next_dynamic_context": array(text, 0)}, "task_id", "next_dynamic_context")
	case "list_agents", "list_agent_statuses", "list_integrations", "list_notification_sources", "preview_notification_repair", "list_pending_reviews", "list_recently_reviewed":
		return list(record)
	case "get_task_context":
		return shape(fields{"entries": records, "warning": text, "decision": record, "template_revision": text, "next_dynamic_context": array(text, 0), "uses_defaults": flag})
	case "get_task_context_entry":
		return shape(fields{"text": text, "truncated": flag})
	case "get_task_worktree":
		return shape(fields{"path": text, "branch": text, "dirty_files": number, "running_sessions": number})
	case "list_worktrees":
		return shape(fields{"projects": records, "unregistered": records, "counts": record})
	case "remove_worktree":
		return shape(fields{"outcome": text, "path": text, "ok": flag})
	case "preview_worktree_cleanup":
		return list(shape(fields{"repo": text, "path": text, "task_id": number, "reason": text}))
	case "clean_eligible_worktrees":
		return shape(fields{"total": number, "completed": number, "removed": number, "skipped": number, "done": flag}, "removed", "skipped", "done")
	case "get_task_diff":
		return shape(fields{"worktreePath": text, "base": text, "mergeBase": text, "files": records, "totals": record, "feedback": record, "github": record}, "base", "mergeBase", "files")
	case "get_diff_content":
		return shape(fields{"status": text, "reviewHash": text, "mergeBase": text, "oldText": nullableText, "newText": nullableText}, "reviewHash", "oldText", "newText")
	case "send_diff_feedback":
		return shape(fields{"feedback": record, "warning": text})
	case "list_sessions":
		return list(session)
	case "get_session", "start_task_agent", "start_global_agent", "start_shell", "rename_session":
		return session
	case "wait_for_session_change":
		return shape(fields{"changed": flag}, "changed")
	case "wait_for_inbox_change":
		item := shape(fields{"id": text, "revision": number, "summary": text, "task_id": number, "task_title": text, "project_id": number, "project_name": text, "source_name": text}, "id", "revision", "summary", "task_id", "task_title", "project_id", "project_name")
		return shape(fields{"changed": flag, "next_cursor": number, "items": array(item, 0)}, "changed", "next_cursor", "items")
	case "get_session_output", "subscribe_session_output":
		return shape(fields{"encoding": enum("utf-8", "base64"), "output": text, "bytes": number, "exited": flag, "truncated": flag, "clamped": flag}, "encoding", "output", "bytes")
	case "send_session_message", "send_session_keys":
		return shape(fields{"bytes_written": number}, "bytes_written")
	case "get_user_activity":
		return shape(fields{"active": flag, "away_for_seconds": number, "clients": records})
	case "list_frontends":
		return list(frontend)
	case "get_frontend", "control_frontend":
		return frontend
	case "get_setup_status":
		return shape(fields{"needed": flag})
	case "list_recent_sessions":
		return shape(fields{"agents": records, "projects": records, "next_offset": number, "skipped": number, "already_imported": number})
	case "import_session", "import_sessions":
		return shape(fields{"workspace_id": number, "projects_created": number, "tasks": records})
	case "preview_pending_check":
		return shape(fields{"eligible": number, "skipped": number})
	case "start_pending_check", "get_pending_check", "cancel_pending_check":
		return shape(fields{"id": text, "state": text, "items": records})
	case "get_github_status":
		return shape(fields{"available": flag})
	case "list_issues":
		return shape(fields{"issues": records, "has_more": flag})
	case "get_issue", "get_pull_request":
		return shape(fields{"number": number, "url": text, "title": text, "body": text, "state": text})
	case "import_issue":
		return shape(fields{"task": task, "already_imported": flag})
	case "list_pull_requests":
		return shape(fields{"state": text, "stale": flag, "prs": records, "reviewed": records})
	case "set_pr_visibility":
		return shape(fields{"hidden": flag})
	case "get_pr_status", "refresh_task_pr_status":
		return shape(fields{"repository": text, "number": number, "lifecycle": text, "ci": record, "stale": flag})
	case "list_task_pr_statuses":
		return shape(fields{"statuses": records})
	case "open_review":
		return shape(fields{"task": task, "pr": record})
	case "post_pr_review":
		return shape(fields{"id": number, "state": text, "html_url": text})
	case "get_pr_context":
		return shape(fields{"github": record, "related_work": records, "related_sessions": records, "live_sessions": records})
	case "get_task_pr_context", "set_task_pr_link":
		return shape(fields{"task_id": number, "links": records, "observed_work": records, "live_sessions": records})
	case "get_activity":
		return shape(fields{"tasks": records, "reviews": record, "stats": record})
	case "list_artifacts":
		return list(artifact)
	case "list_artifact_shares":
		return list(share)
	case "get_artifact_share_url":
		return shape(fields{"url": text}, "url")
	case "update_artifact_share":
		return share
	case "set_artifact_share_auto_update":
		return shape(fields{"ok": flag})
	case "share_artifact":
		share["properties"].(fields)["url"] = text
		share["required"] = []string{"id", "url", "revision"}
		return share
	case "publish_artifact", "rename_artifact", "finalize_artifact_upload":
		return artifact
	case "begin_artifact_upload", "begin_artifact_replacement":
		return shape(fields{"upload_id": text, "upload_url": text, "headers": record, "method": text, "expires_at": number}, "upload_id", "upload_url", "headers")
	case "get_artifact_content":
		return shape(fields{"file": text, "url": text, "content": text, "encoding": enum("utf-8", "base64"), "offset": number, "next_offset": number}, "content", "encoding", "offset")
	case "list_inbox", "get_inbox_history", "list_notifications", "list_feedback", "get_automation_activity":
		return shape(fields{"items": records, "pending_count": number, "has_more": flag})
	case "get_inbox_message", "continue_notification":
		return message
	case "get_inbox_catch_up", "list_task_completions":
		return list(message)
	case "answer_inbox_message", "dismiss_inbox_message", "requeue_inbox_message", "snooze_inbox_message",
		"ask_feedback", "report_completion", "resolve_feedback", "reopen_feedback", "acknowledge_feedback":
		return shape(fields{"outcome": text, "question": message})
	case "get_notification_status":
		return shape(fields{"model_configured": flag, "failed_batch_pending": flag, "pending_count": number})
	case "process_notifications", "update_notification", "get_notification_batch":
		return shape(fields{"id": text, "status": text})
	case "get_notification_action":
		return shape(fields{"state": text, "steps": records})
	case "repair_notifications":
		return shape(fields{"queued": number})
	case "create_notification_source", "update_notification_source":
		return shape(fields{"id": text, "enabled": flag, "name": text})
	case "get_inbox_agent_config", "update_inbox_agent_config", "get_notification_config", "update_notification_config":
		return shape(fields{"profile_id": nullableID, "revision": number, "context_bytes": number, "output_tokens": number, "timeout_seconds": number, "rules": records, "max_reads": number, "replies_paused": flag, "snooze_review_paused": flag})
	case "preview_inbox_rules", "recheck_inbox_message":
		return shape(fields{"revision": number, "message": text, "decision": record})
	case "list_notification_rules":
		return list(ruleSet)
	case "get_notification_rules", "save_notification_rules":
		return ruleSet
	case "suggest_notification_rules":
		return shape(fields{"diagnosis": text, "proposal": records, "changes": records})
	case "preview_notification_rules", "get_notification_rule_preview":
		return shape(fields{"id": text, "rule_set_id": text, "status": text, "error": text})
	case "get_inbox_agent_usage", "get_notification_usage":
		return fields{"type": "object", "description": "Usage by model profile ID."}
	case "get_settings":
		return fields{"type": "object", "additionalProperties": shape(fields{"value": text, "default": text, "options": array(text, 0), "detected": array(text, 0), "local_launch": flag})}
	case "set_setting":
		return shape(fields{"value": text, "default": text, "options": array(text, 0), "detected": array(text, 0), "local_launch": flag})
	case "get_assistant", "update_assistant":
		return shape(fields{"agent": record, "prompts": record, "command_available": flag}, "agent", "prompts")
	case "get_assistant_context", "update_assistant_context":
		return shape(fields{
			"items": records, "revision": text, "use_defaults": flag, "instructions": text,
			"selected": array(text, 0), "unavailable": array(text, 0),
		}, "items", "revision", "use_defaults", "selected", "instructions")
	case "get_global", "update_global":
		return shape(fields{"root_path": text, "agent_id": number, "live": record, "agent": record})
	case "manage_integration":
		return shape(fields{"engine": text, "enabled": flag, "managed": flag})
	case "get_usage":
		return shape(fields{"state": text, "stale": flag, "fetchedAt": nullableText, "windows": records, "plan": text, "credits": record, "extraUsage": fields{"type": []string{"object", "null"}}})
	case "get_telegram", "configure_telegram":
		return shape(fields{"enabled": flag, "bot": text, "paired": flag, "pair_url": text})
	case "get_update_status", "install_update":
		return shape(fields{
			"current": text, "automatic_checks": flag, "disabled_reason": text,
			"last_checked_at": text, "check_error": text, "latest_version": text,
			"release": shape(fields{"version": text, "notes": text, "size": number}),
			"stage":   text, "downloaded": number, "error": text,
		})
	case "create_agent", "update_agent", "set_default_agent":
		return shape(fields{"id": number, "name": text, "command": text, "engine": text, "is_default": flag})
	case "discover_agent_models":
		return shape(fields{"models": fields{"type": []string{"array", "null"}, "items": text}})
	case "get_monitor":
		return shape(fields{"profiles": records, "workspaces": records, "default_profile_id": nullableID})
	case "save_monitor_profile":
		return shape(fields{"id": number, "name": text, "backend": text, "revision": number})
	case "delete_agent", "delete_artifact", "revoke_artifact_share", "delete_project", "delete_workspace", "delete_task", "delete_session", "delete_notification_source", "delete_monitor_profile",
		"remove_task_worktree", "clear_worktree_pointer", "set_diff_viewed", "resize_session", "stop_session", "set_monitor_selection", "test_monitor_profile", "test_inbox_agent", "test_notification_model":
		return shape(fields{"ok": flag})
	}
	return nil
}
