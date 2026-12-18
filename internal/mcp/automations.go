package mcp

import (
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Both rule engines preserve an existing rule's scope when project_id is
// omitted. Passing zero explicitly changes the scope to all boards.
func rulesSchema(notification bool) fields {
	rule := fields{
		"id":         str("Preserve for existing rules. Omit for a new rule."),
		"project_id": integer(0, "Project ID, 0 for all boards. Omission retains an existing scope."),
		"board_key":  str("Preserve the board identity supplied with an existing scoped rule."),
		"text":       nonempty("Rule instructions, up to 8000 bytes."),
		"enabled":    boolean("Whether the rule applies."),
	}
	if notification {
		rule["revision"] = integer(0, "Rule revision from the current set.")
	}
	rules := array(object(rule, "text", "enabled"), 0)
	rules["maxItems"] = 100
	return rules
}

func modelConfig(notification bool) fields {
	props := fields{
		"profile_id":      optionalID("Monitoring profile ID, or null to clear."),
		"revision":        integer(0, "Current saved configuration revision."),
		"context_bytes":   bounded(64000, 8000000, "Model context budget in bytes."),
		"output_tokens":   bounded(1024, 64000, "Generation token budget."),
		"timeout_seconds": bounded(30, 900, "Model request timeout."),
	}
	required := []string{"profile_id", "revision", "context_bytes", "output_tokens", "timeout_seconds"}
	if notification {
		props["max_reads"] = bounded(0, 40, "Maximum tool reads per decision.")
		required = append(required, "max_reads")
	} else {
		props["replies_paused"] = boolean("Pause automatic replies.")
		props["snooze_review_paused"] = boolean("Pause snooze reviews independently.")
		props["rules"] = rulesSchema(false)
		required = append(required, "rules")
	}
	return object(props, required...)
}

func registerAutomationTools(s *mcp.Server, b *bridge) {
	// The API accepts up to 100 rules of 8000 bytes after JSON decoding.
	b = b.withLimit(6 << 20)
	model := b.withTimeout(16 * time.Minute)
	board := integer(0, "Project ID, or 0 for all boards.")
	message := nonempty("Inbox question ID.")
	revision := integer(0, "Revision of the latest rule set from list_notification_rules.")
	setID := nonempty("Rule set ID from list_notification_rules.")
	b.tool(s, "get_automation_activity", readOnly, "Review automation decisions, delivery and handoffs for a board or across all boards.",
		object(fields{"project_id": board, "offset": integer(0, "Rows to skip.")}), b.endpoint("GET /api/automations/activity"))
	b.tool(s, "get_inbox_agent_config", readOnly, "Read automatic reply rules, pause switches, model and revision.", object(nil), b.endpoint("GET /api/inbox-agent/config"))
	b.tool(s, "update_inbox_agent_config", destructive|openWorld, "Replace the Inbox configuration and ordered rules using the current revision. Preserve unrelated rules. Enabled rules may reply automatically on the user's behalf.",
		modelConfig(false), b.endpoint("PUT /api/inbox-agent/config"))
	b.tool(s, "test_inbox_agent", additive|openWorld, "Run a model test using the saved Inbox profile. May incur provider costs.", object(nil), model.endpoint("POST /api/inbox-agent/config/test"))
	b.tool(s, "preview_inbox_rules", additive|openWorld, "Run draft Inbox rules on a message or the newest eligible example in scope. Sends data to the configured model without delivering a reply.",
		object(fields{"question_id": message, "project_id": board, "rules": rulesSchema(false)}, "rules"), model.endpoint("POST /api/inbox-agent/preview"))
	b.tool(s, "recheck_inbox_message", additive|openWorld, "Recheck a failed automatic reply with saved rules and the current message revision. Returns a suggestion without sending it.",
		object(fields{"question_id": message, "revision": integer(1, "Message revision.")}, "question_id", "revision"), model.endpoint("POST /api/inbox-agent/preview"))
	b.tool(s, "get_inbox_agent_usage", readOnly, "Read Inbox model usage by profile.", object(nil), b.endpoint("GET /api/inbox-agent/usage"))

	b.tool(s, "get_notification_config", readOnly, "Read the notification processing profile, limits and revision.", object(nil), b.endpoint("GET /api/notifications/config"))
	b.tool(s, "update_notification_config", destructive|openWorld, "Replace notification model settings using the current configuration revision.",
		modelConfig(true), b.endpoint("PUT /api/notifications/config"))
	b.tool(s, "test_notification_model", additive|openWorld, "Test the saved notification processing profile. May incur provider costs.", object(nil), model.endpoint("POST /api/notifications/config/test"))
	b.tool(s, "get_notification_usage", readOnly, "Read notification processing model usage by profile.", object(nil), b.endpoint("GET /api/notifications/usage"))
	b.tool(s, "list_notification_rules", readOnly, "List versioned notification rule sets, newest first. Use limit=1 for the latest set. Preserve existing IDs and scopes on edit.", object(fields{"limit": integer(1, "Maximum versions."), "offset": integer(0, "Versions to skip.")}), b.endpoint("GET /api/notifications/rules"))
	b.tool(s, "get_notification_rules", readOnly, "Read one notification rule set by ID.", object(fields{"rule_set_id": setID}, "rule_set_id"), b.endpoint("GET /api/notifications/rules/{rule_set_id}"))
	b.tool(s, "save_notification_rules", destructive|openWorld, "Replace all ordered notification rules for future events. Existing pending notifications retain the previous rules, as in the UI.",
		object(fields{"base_revision": revision, "rules": rulesSchema(true)}, "base_revision", "rules"), b.endpoint("PUT /api/notifications/rules", func(a arguments) error {
			a["future_only"] = true
			return nil
		}))
	b.tool(s, "suggest_notification_rules", additive|openWorld, "Ask the configured model to suggest changes from feedback on an Inbox message. Review the proposal before saving.",
		object(fields{"base_revision": revision, "question_id": message, "kind": enum("already_handled", "not_relevant", "wrong_task", "show_similar", "unclear_rule"), "instructions": nonempty("Desired behavior, up to 4000 bytes.")}, "base_revision", "question_id", "kind", "instructions"),
		model.endpoint("POST /api/notifications/rules/improvements"))
	ids := array(integer(1, "Raw notification ID."), 0)
	ids["maxItems"] = 100
	b.tool(s, "preview_notification_rules", additive|openWorld, "Queue a model preview of a saved rule set or draft. Omit event_ids to use recent examples. Poll get_notification_rule_preview with the returned ID.",
		object(fields{"rule_set_id": setID, "event_ids": ids, "rules": rulesSchema(true), "project_id": board}, "rule_set_id"),
		b.endpoint("POST /api/notifications/rules/previews"))
	b.tool(s, "get_notification_rule_preview", readOnly, "Read a queued preview's status, proposed messages and decisions.",
		object(fields{"preview_id": nonempty("ID returned by preview_notification_rules.")}, "preview_id"),
		b.endpoint("GET /api/notifications/rules/previews/{preview_id}"))
}
