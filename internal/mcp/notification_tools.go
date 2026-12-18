package mcp

import "github.com/modelcontextprotocol/go-sdk/mcp"

func registerNotificationTools(s *mcp.Server, b *bridge) {
	b = b.withLimit(4 << 20)
	status := enum("pending", "archived")
	b.tool(s, "list_notifications", readOnly, "Page through raw notifications before or after processing. Defaults to pending.",
		object(fields{"status": status, "offset": integer(0, "Events to skip.")}), b.endpoint("GET /api/notifications"))
	b.tool(s, "get_notification_status", readOnly, "Check the queue, active processing and most recent results.", object(nil), b.endpoint("GET /api/notifications/status"))
	b.tool(s, "process_notifications", destructive|openWorld, "Process pending notifications with the configured model and enabled rules. Check get_notification_status for completion.",
		object(nil), b.endpoint("POST /api/notifications/process"))
	b.tool(s, "update_notification", destructive, "Archive a raw notification or put it back in the pending queue.",
		object(fields{"event_id": integer(1, "Raw notification ID."), "status": status}, "event_id", "status"), b.endpoint("PATCH /api/notifications/{event_id}"))
	b.tool(s, "continue_notification", additive, "Continue an archived notification conversation in a new Inbox item.",
		object(fields{"question_id": nonempty("Notification message ID in the Inbox.")}, "question_id"), b.endpoint("POST /api/notifications/messages/{question_id}/continue"))
	b.tool(s, "get_notification_action", readOnly, "Inspect the steps and results of an approved Inbox action.",
		object(fields{"action_id": nonempty("Action run ID.")}, "action_id"), b.endpoint("GET /api/notifications/actions/{action_id}"))
	b.tool(s, "get_notification_batch", readOnly, "Inspect processing results, reads, metrics and chunks. Input snapshots may contain private conversation data.",
		object(fields{"batch_id": nonempty("Processing batch ID."), "input": boolean("Include the processor input snapshot.")}, "batch_id"), b.withLimit(24<<20).endpoint("GET /api/notifications/batches/{batch_id}"))
	b.tool(s, "preview_notification_repair", readOnly, "List historical notifications eligible for reprocessing and their revisions.", object(nil), b.endpoint("GET /api/notifications/repair"))
	items := array(object(fields{
		"event_id": integer(1, "Candidate ID."), "revision": integer(0, "Reviewed revision."), "batch_id": nonempty("Reviewed batch ID."),
		"url": str("Source URL."), "title": str("Candidate title."), "reason": str("Repair reason."),
	}, "event_id", "revision", "batch_id"), 1)
	items["maxItems"] = 100
	b.tool(s, "repair_notifications", destructive, "Requeue only the selected candidates returned by preview_notification_repair. Stale candidates are rejected.",
		object(fields{"items": items}, "items"), b.endpoint("POST /api/notifications/repair"))

	sourceID := nonempty("Source ID from list_notification_sources.")
	b.tool(s, "list_notification_sources", readOnly, "List notification sources and their sync status.", object(nil), b.endpoint("GET /api/notifications/sources"))
	b.tool(s, "create_notification_source", additive|openWorld, "Connect a GitHub notification source using the server's signed-in account.",
		object(fields{"name": nonempty("Source name.")}, "name"), b.endpoint("POST /api/notifications/sources", func(a arguments) error {
			a["provider"], a["config"] = "github", fields{}
			return nil
		}))
	b.tool(s, "update_notification_source", destructive|openWorld, "Enable or pause synchronization of a notification source.",
		object(fields{"source_id": sourceID, "enabled": boolean("Enable fetching.")}, "source_id", "enabled"), b.endpoint("PATCH /api/notifications/sources/{source_id}"))
	b.tool(s, "delete_notification_source", destructive, "Remove a notification source with user approval.",
		object(fields{"source_id": sourceID}, "source_id"), b.endpoint("DELETE /api/notifications/sources/{source_id}"))
}
